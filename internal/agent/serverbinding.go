package agent

// The engine-side server binding as ONE value (2026-09-20 architecture review, plan C item 9).
// Three public specs move a session or a spawn onto a server — RebindSpec for a model change,
// UpstreamSpec for a `/server` switch, DelegationTarget for a routed delegation — and each used
// to carry its own copy of the rule for which Config fields it writes, which it skips, and what
// its zero means. serverBinding is that rule stated once: every field is a POINTER, presence is
// non-nil, and there is exactly one projection. What differs between the three specs is only
// WHICH fields each states, and that lives in the constructors below, where the spec's public
// contract (a plain int whose zero is applied, a pointer whose nil is silence, a window kept when
// the target names none) becomes a present-or-absent choice.
//
// Nothing here dials, locks or mutates an Agent: applyTo is a pure function over a Config copy,
// which is what lets the routed spawn — which has no child Agent yet when it composes the child's
// Config — project through the same value Rebind and SwitchUpstream do (ratified design call:
// "Presence on the engine binding is pointer fields").

import (
	"time"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/provider"
)

// serverBinding is one server's bindings with presence typed in: a nil field says NOTHING about
// that binding and whatever the Config holds stands; a non-nil field REPLACES the Config's value as
// written, the zero included. There is no third state — a "reset" is a present zero (a Model of
// `""` unbinds the model, a MaxOutputTokens of 0 drops the pin), never a special value, which is
// ADR 0046's own idiom for RebindSpec.MaxOutputTokens applied to every field alike.
type serverBinding struct {
	// The dial facts and the seat's human words (domain.Config's fields of the same name).
	Endpoint          *string
	APIKey            *string
	Wire              *string
	ServerName        *string
	ServerDescription *string
	// RequestExtra is the server's `request-extra:` passthrough (ADR 0085), a dial fact like the
	// endpoint: the canonical JSON dialOptions hands the Client, "" for an entry that names none.
	RequestExtra *string
	// APIPrefix is the server's `api-prefix:` (domain.Config.APIPrefix), a dial fact like the
	// endpoint: the path dialOptions hands the Client, "" for `/v1` and `/` for none.
	APIPrefix *string
	// StreamIdleTimeout is the server's stream-idle window (domain.Config.StreamIdleTimeout), a dial
	// fact like the endpoint: how long a stream from THIS server may stay silent, which dialOptions
	// hands the Client and the delegate fold bounds read off the Config. Present 0 turns the cut off.
	StreamIdleTimeout *time.Duration
	// The per-model bindings: the wire model id and the system-prompt template.
	Model        *string
	SystemPrompt *string
	// The token bounds (domain.ContextConfig's fields of the same name).
	MaxContextTokens        *int
	WorkingWindow           *int
	MaxOutputTokens         *int
	ResponseReserveFraction *float64
	// Profile is the model profile with its tool-roster axis (ADR 0044, ADR 0057).
	Profile *domain.ModelProfile
	// EffortDialect is stated in the provider's vocabulary, as every spec states it, and is
	// mirrored onto the Config in the domain's through toDomainDialect (wire.go).
	EffortDialect *provider.EffortDialect
	// Bypass is the delegation posture flag (ADR 0045 §2).
	Bypass *bool
	// Price is the server's `price:` with its presence (domain.Config.Price, ADR 0093 decision 3):
	// not a dial fact — it never reaches the wire — but a fact about the server a call goes to, so
	// it moves wherever the dial facts move and every recorded call is priced at the server it hit.
	Price *domain.ServerPrice
	// Vision is the server's `vision:` opt-in (domain.Config.Vision): like Price not a dial fact but
	// a fact about the server, so it moves with the dial facts. A model change never states it —
	// RebindSpec's fields are always present, so carrying it there would reset it on every rebind.
	Vision *bool
	// ServerEphemeral says the server is the one-run `--endpoint` entry (domain.Config.ServerEphemeral):
	// a fact about the server for Vision's reason, and absent from a model change for the same one.
	ServerEphemeral *bool
}

// applyTo projects the binding onto cfg and returns the result: every present field replaces the
// matching Config field as written, every absent field leaves it as cfg had it. It is PURE — cfg
// is a value, the return is a fresh value, and nothing else is read or written — so a caller that
// validates before committing (Rebind) projects onto a copy and assigns on success, and a caller
// composing a Config for an Agent that does not exist yet (the routed spawn) projects the same way.
func (b serverBinding) applyTo(cfg domain.Config) domain.Config {
	if b.Endpoint != nil {
		cfg.Endpoint = *b.Endpoint
	}
	if b.APIKey != nil {
		cfg.APIKey = *b.APIKey
	}
	if b.Wire != nil {
		cfg.Wire = *b.Wire
	}
	if b.ServerName != nil {
		cfg.ServerName = *b.ServerName
	}
	if b.ServerDescription != nil {
		cfg.ServerDescription = *b.ServerDescription
	}
	if b.RequestExtra != nil {
		cfg.RequestExtra = *b.RequestExtra
	}
	if b.APIPrefix != nil {
		cfg.APIPrefix = *b.APIPrefix
	}
	if b.StreamIdleTimeout != nil {
		cfg.StreamIdleTimeout = *b.StreamIdleTimeout
	}
	if b.Model != nil {
		cfg.Model = *b.Model
	}
	if b.SystemPrompt != nil {
		cfg.SystemPrompt = *b.SystemPrompt
	}
	if b.MaxContextTokens != nil {
		cfg.Context.MaxContextTokens = *b.MaxContextTokens
	}
	if b.WorkingWindow != nil {
		cfg.Context.WorkingWindow = *b.WorkingWindow
	}
	if b.MaxOutputTokens != nil {
		cfg.Context.MaxOutputTokens = *b.MaxOutputTokens
	}
	if b.ResponseReserveFraction != nil {
		cfg.Context.ResponseReserveFraction = *b.ResponseReserveFraction
	}
	if b.Profile != nil {
		cfg.Profile = *b.Profile
	}
	if b.EffortDialect != nil {
		cfg.EffortDialect = toDomainDialect(*b.EffortDialect)
	}
	if b.Bypass != nil {
		cfg.Bypass = *b.Bypass
	}
	if b.Price != nil {
		cfg.Price = *b.Price
	}
	if b.Vision != nil {
		cfg.Vision = *b.Vision
	}
	if b.ServerEphemeral != nil {
		cfg.ServerEphemeral = *b.ServerEphemeral
	}
	return cfg
}

// binding states a model change as a serverBinding: the per-model bindings — Model, SystemPrompt,
// MaxContextTokens, Profile — and the server's EffortDialect are always present, applied as the
// spec states them, the zero included (see each field's contract in rebind.go); the two optional
// bounds and the price pass through as the pointers they already are, so a spec silent about one
// leaves it exactly where the bind or the move that set it put it. The dial facts, the seat's words,
// the working window, the vision opt-in and the ephemeral mark are never a model change's to state,
// so they stay absent — the stream-idle window among the dial facts: Rebind never dials, so a window
// stated here would move the fold bounds while the Client kept the window it was dialled with.
func (s RebindSpec) binding() serverBinding {
	return serverBinding{
		Model:                   &s.Model,
		SystemPrompt:            &s.SystemPrompt,
		MaxContextTokens:        &s.MaxContextTokens,
		MaxOutputTokens:         s.MaxOutputTokens,
		ResponseReserveFraction: s.ResponseReserveFraction,
		Profile:                 &s.Profile,
		EffortDialect:           &s.EffortDialect,
		Price:                   s.Price,
	}
}

// binding states a server switch as a serverBinding: the dial facts — the request-extra
// passthrough among them, "" included, so a move to an entry that names none clears the retired
// one's, and the API prefix, "" included, so a move off a `/` server dials `/v1` again — the price (unpriced included, so a move off a priced server never bills the new one at
// the retired rate), the vision opt-in (false included, so a move off a vision server never sends
// the new one an image), the ephemeral mark (false included, so a move off the `--endpoint` entry
// stops calling the server ephemeral) and the seat's human words are present, and so are all four
// token bounds — applied as the spec states them, the zeroes included, because an absent pin is a
// fact about the new server rather than a licence to keep the retired one's number (see each field's contract in rebind.go).
// The stream-idle window is the one dial fact that passes through as the pointer it already is: nil
// keeps the session's window, a stated one replaces it (UpstreamSpec.StreamIdleTimeout).
// Model is present as `""`: a switch UNBINDS
// the model rather than guessing what the new server serves (ADR 0024), and that unbinding is a
// present zero here, not an absence. The system prompt, the profile, the effort dialect and the
// posture stand until the new server's first observed model binds through Rebind.
func (s UpstreamSpec) binding() serverBinding {
	unbound := ""
	return serverBinding{
		Endpoint:                &s.Endpoint,
		APIKey:                  &s.APIKey,
		Wire:                    &s.Wire,
		ServerName:              &s.ServerName,
		ServerDescription:       &s.ServerDescription,
		RequestExtra:            &s.RequestExtra,
		APIPrefix:               &s.APIPrefix,
		StreamIdleTimeout:       s.StreamIdleTimeout,
		Price:                   &s.Price,
		Vision:                  &s.Vision,
		ServerEphemeral:         &s.ServerEphemeral,
		Model:                   &unbound,
		MaxContextTokens:        &s.MaxContextTokens,
		WorkingWindow:           &s.WorkingWindow,
		MaxOutputTokens:         &s.MaxOutputTokens,
		ResponseReserveFraction: &s.ResponseReserveFraction,
	}
}

// binding states a routed delegation's target as a serverBinding, with every field's contract from
// delegationtarget.go read as presence: the dial facts (the request-extra passthrough and the API
// prefix among them, "" included, so a child routed to an entry that names none never keeps the
// parent's), the
// target's price (unpriced included, for the passthrough's reason), its vision opt-in (false
// included, for the same reason), the ephemeral mark as a present false (a target is always a
// configured `servers:` entry, so a child of an `--endpoint` session never inherits the mark), the
// target's entry name as
// ServerName, Model, WorkingWindow, MaxOutputTokens and Profile are always
// present (their zeroes ARE the target's answer); ContextWindow is present only
// when positive, since a target that names no window leaves the parent's standing rather than
// building the child windowless, and a negative cannot be meant so it folds in with 0;
// ResponseReserveFraction is present only when positive, since an entry that states no share
// leaves the parent's run-wide split standing; EffortDialect is present only when the target names
// one, since the zero there says "this target names none" and keeps the parent's shape; Bypass
// passes through as the pointer it already is (ADR 0045 §2's replace-or-inherit rule), and so does
// StreamIdleTimeout (nil keeps the parent's window, a stated one is the target server's). The name is
// the one of the seat's human words a target states — it identifies the server the child dials,
// where the parent's name would describe the box the child left; the description and the system
// prompt are not a target's to state.
func (t *DelegationTarget) binding() serverBinding {
	configured := false
	b := serverBinding{
		Endpoint:          &t.Endpoint,
		APIKey:            &t.APIKey,
		Wire:              &t.Wire,
		ServerName:        &t.ServerName,
		RequestExtra:      &t.RequestExtra,
		APIPrefix:         &t.APIPrefix,
		Price:             &t.Price,
		Vision:            &t.Vision,
		ServerEphemeral:   &configured,
		Model:             &t.Model,
		WorkingWindow:     &t.WorkingWindow,
		MaxOutputTokens:   &t.MaxOutputTokens,
		Profile:           &t.Profile,
		Bypass:            t.Bypass,
		StreamIdleTimeout: t.StreamIdleTimeout,
	}
	if t.ContextWindow > 0 {
		b.MaxContextTokens = &t.ContextWindow
	}
	if t.ResponseReserveFraction > 0 {
		b.ResponseReserveFraction = &t.ResponseReserveFraction
	}
	if t.EffortDialect != provider.EffortDialectNone {
		b.EffortDialect = &t.EffortDialect
	}
	return b
}
