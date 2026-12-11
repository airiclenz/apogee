package agent

// Coverage for Agent.SwitchUpstream (ADR 0024) — the engine half of a server switch. It proves
// the four properties the host's /server verb rests on: the wire target moves as ONE fresh
// provider client (endpoint and key together), the model is left UNBOUND so the new server's
// first observed model binds through the ordinary Rebind, the two token bounds the new server
// pins move WITH it (ADR 0045's window, ADR 0046's reply cap), and everything that is session
// state rather than a per-server fact survives the move. The white-box package placement is what
// lets these inject a fake Responder through newAgent and read the swapped bindings directly.

import (
	"context"
	"errors"
	"iter"
	"slices"
	"testing"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/provider"
	"github.com/airiclenz/apogee/internal/stubllm"
)

// modelBindingResponder is echoResponder plus the optional SetModel binder Rebind reaches for,
// and a count of the requests it answered — so a test can prove a Rebind and an Exchange AFTER a
// switch never reach the responder the switch retired.
type modelBindingResponder struct {
	reply    string
	bound    []string
	requests int
}

func (r *modelBindingResponder) Stream(context.Context, provider.Request) iter.Seq[provider.Delta] {
	r.requests++
	return streamReply(r.reply)
}

func (r *modelBindingResponder) SetModel(model string) { r.bound = append(r.bound, model) }

// TestSwitchUpstreamUnbindsTheModelAndKeepsTheSession: a switch moves the endpoint and the key,
// leaves NO model bound (Submit refuses with errNoModelBound until the new server's first
// Rebind), resets the per-model estimator and the compaction latch, and costs the user nothing
// of their conversation — the same "session state is not a per-server fact" posture Rebind takes.
func TestSwitchUpstreamUnbindsTheModelAndKeepsTheSession(t *testing.T) {
	cfg := baseConfig(&recordingSink{})
	cfg.APIKey = "old-key"
	responder := scriptedResponder(t, contentTurn("kept"))

	a, err := newAgent(cfg, responder)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	runExchange(t, a, "remember this")
	before := a.conv.Messages()
	estimator := a.tokens
	a.turns.foldSaturated() // the latch a switch must clear: it was judged against the old window
	a.turns.foldFaulted()   // and the stand-down latch beside it: that fold faulted on the old server

	if err := a.SwitchUpstream(UpstreamSpec{Dial: domain.Dial{Endpoint: "http://elsewhere.invalid:9999", APIKey: "new-key"}}); err != nil {
		t.Fatalf("SwitchUpstream: %v", err)
	}

	if a.cfg.Endpoint != "http://elsewhere.invalid:9999" {
		t.Errorf("endpoint = %q after the switch, want the new one", a.cfg.Endpoint)
	}
	if a.cfg.APIKey != "new-key" {
		t.Errorf("api key = %q after the switch, want the new server's", a.cfg.APIKey)
	}
	if a.cfg.Model != "" {
		t.Errorf("model = %q after the switch, want it UNBOUND", a.cfg.Model)
	}
	if err := a.Submit(domain.UserInput{Text: "too early"}); !errors.Is(err, errNoModelBound) {
		t.Errorf("Submit in the unbound gap err = %v, want errNoModelBound", err)
	}
	if a.tokens == estimator {
		t.Error("the token estimator survived the switch; its calibration described the old model")
	}
	if a.turns.compactSat {
		t.Error("the compaction saturation latch survived the switch")
	}
	if a.turns.compactFailed {
		t.Error("the compaction stand-down latch survived the switch; it judged the retired server")
	}

	after := a.conv.Messages()
	if len(after) != len(before) {
		t.Fatalf("conversation length = %d after the switch, want %d", len(after), len(before))
	}
	for i := range before {
		if after[i].Role != before[i].Role || after[i].Content != before[i].Content {
			t.Errorf("message %d = %+v after the switch, want %+v", i, after[i], before[i])
		}
	}
}

// TestSwitchUpstreamSwapsTheProviderClient: the switch really re-points the wire. It dials a NEW
// client through the Dialer — the new endpoint and the new key together, with no model bound — and
// the Rebind that follows binds the new server's model on THAT client, whose request is the only
// one after the switch; the retired responder sees neither the SetModel nor the request. This is
// the "a new Client, not a mutated one" contract in action, observed at the dial seam (the header
// the key becomes on the wire is the provider client's own contract, apikey_test.go).
func TestSwitchUpstreamSwapsTheProviderClient(t *testing.T) {
	const (
		oldEndpoint = "http://old.local:1111"
		newEndpoint = "http://new.local:2222"
	)
	retired := &modelBindingResponder{reply: "from the old server"}
	fresh := &modelBindingResponder{reply: "from the new server"}
	dialer := dialerAnswering(func(endpoint string) provider.Responder {
		if endpoint == newEndpoint {
			return fresh
		}
		return retired
	})

	cfg := baseConfig(&recordingSink{})
	cfg.Endpoint = oldEndpoint
	cfg.APIKey = "old-key"

	a, err := New(cfg, WithDialer(dialer.dial))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	runExchange(t, a, "before the switch")
	answered := retired.requests

	if err := a.SwitchUpstream(UpstreamSpec{Dial: domain.Dial{Endpoint: newEndpoint, APIKey: "new-key"}}); err != nil {
		t.Fatalf("SwitchUpstream: %v", err)
	}
	// The new server's first observed model, applied through the ONE binding path.
	if err := a.Rebind(RebindSpec{Model: "new-model", MaxContextTokens: 16384}); err != nil {
		t.Fatalf("Rebind after the switch: %v", err)
	}
	runExchange(t, a, "after the switch")

	if len(retired.bound) != 0 {
		t.Errorf("the retired responder was rebound to %v; the client did not actually swap", retired.bound)
	}
	if retired.requests != answered {
		t.Errorf("the retired responder answered %d requests, want %d — the wire still points at it", retired.requests, answered)
	}

	dials := dialer.dialled()
	if len(dials) != 2 {
		t.Fatalf("dials through the seam = %+v, want the session's and the switch's", dials)
	}
	if want := (dialRecord{endpoint: newEndpoint, model: "", apiKey: "new-key", wire: provider.WireOpenAI, idEndpoint: newEndpoint}); dials[1] != want {
		t.Errorf("the switch dialled %+v, want %+v — endpoint and key move together, with no model bound", dials[1], want)
	}
	if !slices.Equal(fresh.bound, []string{"new-model"}) {
		t.Errorf("the new client was bound to %v, want the Rebind's %q", fresh.bound, "new-model")
	}
	if fresh.requests != 1 {
		t.Errorf("the new client answered %d requests, want exactly the Exchange after the switch", fresh.requests)
	}
}

// TestSwitchUpstreamRefusedMidExchange: an Exchange left open by a cancel refuses the switch with
// ErrInputPending (the Rebind / ClearContext / RestoreSession idle-only class), and every binding
// — endpoint, key, model, and the client itself — stands.
func TestSwitchUpstreamRefusedMidExchange(t *testing.T) {
	cfg := baseConfig(&recordingSink{})
	cfg.APIKey = "old-key"
	responder := blockingResponder{started: make(chan struct{})}

	a, err := newAgent(cfg, responder)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	if err := a.Submit(domain.UserInput{Text: "slow"}); err != nil {
		t.Fatalf("Submit: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-responder.started
		cancel()
	}()
	if _, err := a.Step(ctx); err != nil {
		t.Fatalf("Step: %v", err)
	}
	if !a.InExchange() {
		t.Fatal("the cancelled Exchange is not open; the refusal below would prove nothing")
	}

	err = a.SwitchUpstream(UpstreamSpec{Dial: domain.Dial{Endpoint: "http://elsewhere.invalid:9999", APIKey: "new-key"}})
	if !errors.Is(err, domain.ErrInputPending) {
		t.Errorf("SwitchUpstream mid-Exchange err = %v, want ErrInputPending", err)
	}
	assertUpstreamUnmoved(t, a, "old-key")
}

// TestSwitchUpstreamRefusesAnEmptyEndpoint: the construction requirement did not vanish, it moved
// — a spec naming no endpoint is refused with the same errMissingEndpoint sentinel, and nothing
// is committed.
func TestSwitchUpstreamRefusesAnEmptyEndpoint(t *testing.T) {
	cfg := baseConfig(&recordingSink{})
	cfg.APIKey = "old-key"

	a, err := newAgent(cfg, echoResponder(t, "unreached"))
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	if err := a.SwitchUpstream(UpstreamSpec{Dial: domain.Dial{APIKey: "new-key"}}); !errors.Is(err, errMissingEndpoint) {
		t.Errorf("SwitchUpstream with no endpoint err = %v, want errMissingEndpoint", err)
	}
	assertUpstreamUnmoved(t, a, "old-key")
}

// TestSwitchUpstreamCarriesTheNewServersTokenBounds: a mid-session move takes the new server's own
// two bounds — the `context-window:` its entry pins (ADR 0045) and its `max-output-tokens:` (ADR
// 0046) — because both describe the SLOT rather than the conversation, and the retired server's
// numbers describe a machine this session no longer talks to.
//
// A thin driver of the binding: which Config cells a switch states, the zeroes included, is
// TestServerBindingApplyTo's row, so this pins only what the table cannot see — that a switch
// projects through it and the Budget and the reply cap read the arrived-at numbers.
func TestSwitchUpstreamCarriesTheNewServersTokenBounds(t *testing.T) {
	cfg := baseConfig(&recordingSink{})
	cfg.Context.MaxContextTokens = 8192
	cfg.Context.MaxOutputTokens = 2048

	a, err := newAgent(cfg, &modelBindingResponder{reply: "unreached"})
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}

	if err := a.SwitchUpstream(UpstreamSpec{
		Dial: domain.Dial{Endpoint: "http://big.invalid:9999"}, MaxContextTokens: 131072, MaxOutputTokens: 16384,
	}); err != nil {
		t.Fatalf("SwitchUpstream onto the pinned entry: %v", err)
	}

	if got := a.budget().ContextLimit; got != 131072 {
		t.Errorf("budget window = %d after the switch, want the new entry's pinned 131072", got)
	}
	if got := a.maxOutputTokens(); got != 16384 {
		t.Errorf("reply cap = %d after the switch, want the new entry's pinned 16384", got)
	}
}

// TestSwitchUpstreamCarriesTheNewServersResponseReserveShare: the third statement a move makes about
// the server it lands on — how that server's window is SPLIT for the reply, the share the caller
// resolved from the new entry's `response-reserve:` over the top-level key. It follows the two bounds
// above for their reason, and — the table's row — a spec stating none puts the split back to the
// engine's own built-in share rather than dividing the new server's window the retired server's way.
//
// A thin driver of the binding, like the bounds': it pins only that a switch projects through it,
// asserted through the Budget because the share is only interesting insofar as it moves the tokens
// actually held back.
func TestSwitchUpstreamCarriesTheNewServersResponseReserveShare(t *testing.T) {
	cfg := baseConfig(&recordingSink{})
	cfg.Context.MaxContextTokens = 8192

	a, err := newAgent(cfg, &modelBindingResponder{reply: "unreached"})
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}

	if err := a.SwitchUpstream(UpstreamSpec{
		Dial: domain.Dial{Endpoint: "http://halved.invalid:9999"}, MaxContextTokens: 100000, ResponseReserveFraction: 0.5,
	}); err != nil {
		t.Fatalf("SwitchUpstream onto the entry stating a share: %v", err)
	}

	if got := a.budget().ResponseReserve; got != 50000 {
		t.Errorf("reply reserve = %d after the switch, want the new entry's half of 100,000", got)
	}
}

// assertUpstreamUnmoved checks that a refused SwitchUpstream left every binding it would have
// committed exactly as baseConfig set it — including the injected fake Responder, which a
// committed switch would have replaced with a real provider client.
func assertUpstreamUnmoved(t *testing.T, a *Agent, apiKey string) {
	t.Helper()
	if a.cfg.Endpoint != "http://localhost:0" {
		t.Errorf("endpoint = %q after the refusal, want it unchanged", a.cfg.Endpoint)
	}
	if a.cfg.APIKey != apiKey {
		t.Errorf("api key = %q after the refusal, want %q", a.cfg.APIKey, apiKey)
	}
	if a.cfg.Model != "test-model" {
		t.Errorf("model = %q after the refusal, want it still bound", a.cfg.Model)
	}
	if _, swapped := a.seating.upstream.responder().(*provider.Client); swapped {
		t.Error("a refused SwitchUpstream still swapped in a real provider client")
	}
}

// TestSwitchUpstreamClosesTheClientItReplaces: a switch is the moment the retired client becomes
// unreachable, so the session tears it down — but only when it OWNS it. A session speaking over a
// client somebody else built (a shared one, ownsUpstream false) leaves it running, and the client
// the switch dials is owned in its turn, so the next switch retires it the same way.
func TestSwitchUpstreamClosesTheClientItReplaces(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		owns       bool
		wantCloses int
	}{
		{name: "owned client is torn down", owns: true, wantCloses: 1},
		{name: "shared client is left running", owns: false, wantCloses: 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			retired := &closingResponder{}
			a, err := newAgent(baseConfig(&recordingSink{}), retired)
			if err != nil {
				t.Fatalf("newAgent: %v", err)
			}
			a.seating.ownsUpstream = tc.owns

			if err := a.SwitchUpstream(UpstreamSpec{Dial: domain.Dial{Endpoint: "http://new.local:1234"}}); err != nil {
				t.Fatalf("SwitchUpstream: %v", err)
			}
			if retired.closes != tc.wantCloses {
				t.Errorf("retired client closed %d times, want %d", retired.closes, tc.wantCloses)
			}
			if !a.seating.ownsUpstream {
				t.Error("the session does not own the client the switch dialled — nothing would ever close it")
			}
			if _, ok := a.seating.upstream.responder().(*provider.Client); !ok {
				t.Errorf("Upstream = %T after the switch, want the fresh *provider.Client", a.seating.upstream.responder())
			}
		})
	}
}

// TestSwitchUpstreamDialsTheNewServersAPIPrefix: the API prefix rides a switch as a dial fact. A
// session on a default server moves to one whose API has no prefix, and its next request reaches
// /chat/completions there; moving on to a default server again reaches /v1/chat/completions — the
// `/` of the server it left is never carried. Each stub serves only its own prefix, so a request on
// the wrong path lands in its Strays, never its Requests.
func TestSwitchUpstreamDialsTheNewServersAPIPrefix(t *testing.T) {
	t.Parallel()

	script := func() stubllm.Script { return stubllm.Script{Turns: []stubllm.Turn{{Text: "ok"}}} }
	home := stubllm.New(t, script())
	bare := stubllm.New(t, script(), stubllm.WithAPIPrefix("/"))
	back := stubllm.New(t, script())

	cfg := baseConfig(&recordingSink{})
	cfg.Endpoint = home.URL
	a, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	runExchange(t, a, "on the home server")

	hops := []struct {
		name   string
		srv    *stubllm.Server
		prefix string
	}{
		{name: "the server with no prefix", srv: bare, prefix: "/"},
		{name: "a default server again", srv: back, prefix: ""},
	}
	for _, hop := range hops {
		if err := a.SwitchUpstream(UpstreamSpec{Dial: domain.Dial{Endpoint: hop.srv.URL, APIPrefix: hop.prefix}}); err != nil {
			t.Fatalf("SwitchUpstream to %s: %v", hop.name, err)
		}
		if err := a.Rebind(RebindSpec{Model: testModel, MaxContextTokens: 16384}); err != nil {
			t.Fatalf("Rebind on %s: %v", hop.name, err)
		}
		runExchange(t, a, "on "+hop.name)
	}

	assertServedOnItsPrefix(t, "the home server", home)
	for _, hop := range hops {
		assertServedOnItsPrefix(t, hop.name, hop.srv)
	}
}
