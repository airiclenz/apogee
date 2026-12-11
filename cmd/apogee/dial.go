package main

// The dial facts of a server entry, and the two things they build (ADR 0083 §4 as amended
// 2026-09-30).
//
// An entry reaches the wire through two host-built values: the Client a request is sent on and
// the heartbeat Monitor that observes the server. Both are built HERE, from one upstreamBinding,
// so the options each needs are spelled once — a new Client-side entry key is the binding's
// field and a line in this file, not an edit at every site that dials. The engine's own dial
// fields — on the Config it is built from, the UpstreamSpec a move switches it with, the
// DelegationTarget a routed child dials — and the probe's are projected from the same binding
// here too (fillDial, upstreamSpec, delegationTarget, probeDial, labelDiscovery): each sets dial
// fields only and never the model, which stays the caller's.
//
// The split between the two is the facts' own. The Client carries the key, the wire and the
// `request-extra:` passthrough, because every body it sends must; the forced dialect does not
// ride on it, because the dialect a request is encoded in is ranked by the caller against an
// observation. The Monitor carries the key, the wire and the forced `effort-dialect:`, because
// that verdict overrules what discovery detects; it never carries request-extra, because a
// discovery probe sends no body to merge it into. Both carry the entry's `api-prefix:`, because
// every standard path either one asks — a chat call, the models probe — hangs off it.
//
// One field of the binding is not a dial fact at all: the entry's `price:` (ADR 0093 decision 3).
// Neither the Client nor the Monitor reads it — it never reaches the wire — but it is a fact about
// the server a call goes to, so it rides the binding to every engine projection (fillDial,
// upstreamSpec, delegationTarget) and the bind, a `/server` move and a routed delegation each carry
// the price of the server they dial. The entry's `vision:` opt-in rides beside it for the same
// reason: whether a server accepts images is a fact about the server, never sent on the wire.
//
// The stream-idle window is the third such field: a dial fact of the ENGINE's Client — how long a
// stream from this server may sit silent before it is cut — that the host-built Client and Monitor
// never carry. A naming call or a discovery probe is one short request, not a session's stream, and
// handing it a window sized for one slow server's prefill (or 0, the cut off) would bound it by a
// rule written for something else, so both keep the provider's own default. The window is resolved
// by the caller that projects the binding to the engine (config.ResolveStreamIdleTimeout over the
// root key), never by bindingOfEntry, which knows no root.

import (
	"github.com/airiclenz/apogee"
	"github.com/airiclenz/apogee/internal/config"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/heartbeat"
	"github.com/airiclenz/apogee/internal/probe"
	"github.com/airiclenz/apogee/internal/provider"
)

// bindingOfEntry is entry's dial facts, dialled with apiKey — the key resolved for it, which the
// entry itself never holds in the clear. Model is the entry's own `model:` pin, "" when it pins
// none; a caller that has already resolved a model sets Model on the result.
//
// StreamIdleTimeout is left 0, which on the engine means "the cut is off": the entry's own
// `stream-idle-timeout:` ranks over a root key this function is not handed, so a caller that
// projects the result to the engine (fillDial, upstreamSpec, delegationTarget) sets the window it
// resolved first — config.ResolveStreamIdleTimeout(entry.StreamIdleTimeout, root), the way it
// resolves the entry's `context-window:` beside it. A caller that only builds a Client or a Monitor
// needs none.
func bindingOfEntry(entry config.ServerEntry, apiKey string) upstreamBinding {
	return upstreamBinding{
		Endpoint:      entry.Endpoint,
		Model:         entry.Model,
		APIKey:        apiKey,
		Wire:          entry.Wire,
		RequestExtra:  string(entry.RequestExtra),
		APIPrefix:     entry.APIPrefix,
		EffortDialect: entry.EffortDialect,
		Price:         priceOfEntry(entry.Price),
		Vision:        entry.Vision,
	}
}

// priceOfEntry is an entry's `price:` as the engine prices a call by (ADR 0093 decision 2): the
// three rates per 1M tokens, with `cached-input:` resolved to the input rate when the entry leaves
// it out (config.Price.CachedInputRate), and whether the entry states a price at all. An entry with
// no `price:` is the unpriced zero.
func priceOfEntry(price config.Price) domain.ServerPrice {
	if !price.IsStated() {
		return domain.ServerPrice{}
	}
	return domain.ServerPrice{
		Rate: domain.Price{
			Input:       price.Input,
			Output:      price.Output,
			CachedInput: price.CachedInputRate(),
		},
		IsStated: true,
	}
}

// bindingOfTarget is the dial facts a Delegation target was resolved with. EffortDialect stays
// "": a target carries no forced spelling, only the dialect its landing beat ranked
// (DelegationTarget.EffortDialect), which its caller keeps beside the binding. StreamIdleTimeout is
// the window the target states — the host always states one (resolveDelegationTarget) — and 0 for a
// target that states none.
func bindingOfTarget(target *apogee.DelegationTarget) upstreamBinding {
	binding := upstreamBinding{
		Endpoint:     target.Endpoint,
		Model:        target.Model,
		APIKey:       target.APIKey,
		Wire:         target.Wire,
		RequestExtra: target.RequestExtra,
		APIPrefix:    target.APIPrefix,
		Price:        target.Price,
		Vision:       target.Vision,
	}
	if target.StreamIdleTimeout != nil {
		binding.StreamIdleTimeout = *target.StreamIdleTimeout
	}
	return binding
}

// bindingOfConfig is the dial facts an assembled engine Config carries. EffortDialect stays "" for
// the reason bindingOfTarget's does: Config.EffortDialect is the ranked dialect, not the entry's
// forced spelling.
func bindingOfConfig(cfg apogee.Config) upstreamBinding {
	return upstreamBinding{
		Endpoint:          cfg.Endpoint,
		Model:             cfg.Model,
		APIKey:            cfg.APIKey,
		Wire:              cfg.Wire,
		RequestExtra:      cfg.RequestExtra,
		APIPrefix:         cfg.APIPrefix,
		StreamIdleTimeout: cfg.StreamIdleTimeout,
		Price:             cfg.Price,
		Vision:            cfg.Vision,
	}
}

// Client builds a Client dialled from the binding: its endpoint and model, with the key, the wire,
// the API prefix and the request-extra passthrough. opts are the caller's own — a timeout, a
// retry budget — and are applied after the dial facts. The stream-idle window is not among them:
// the Client this builds serves the host's own short calls and keeps the provider's default cut
// (see the file comment).
func (b upstreamBinding) Client(opts ...provider.Option) *provider.Client {
	dial := []provider.Option{
		provider.WithAPIKey(b.APIKey),
		provider.WithWire(provider.WireFor(b.Wire)),
		provider.WithAPIPrefix(b.APIPrefix),
		provider.WithRequestExtra(b.RequestExtra),
	}
	return provider.NewClient(b.Endpoint, b.Model, append(dial, opts...)...)
}

// Monitor builds the heartbeat Monitor that observes the binding's server, with Model as its
// discovery hint: the key, the wire, the API prefix and the forced effort dialect. It never
// carries request-extra, nor the stream-idle window — a discovery probe streams nothing.
func (b upstreamBinding) Monitor() *heartbeat.Monitor {
	return heartbeat.NewMonitor(b.Endpoint, b.Model, b.APIKey, b.monitorOptions()...)
}

// monitorOptions is the dial a discovery is built on besides its endpoint, model hint and key: the
// forced effort dialect, the wire and the API prefix. The Monitor and `apogee probe`'s discovery
// (probeDial) both take it, so a discovery dial fact is a line here and reaches both.
func (b upstreamBinding) monitorOptions() []provider.Option {
	return []provider.Option{
		provider.WithEffortDialect(provider.EffortDialectFor(b.EffortDialect)),
		provider.WithWire(provider.WireFor(b.Wire)),
		provider.WithAPIPrefix(b.APIPrefix),
	}
}

// fillDial sets cfg's dial fields from the binding — the endpoint, the key, the wire, the API
// prefix, the request-extra passthrough and the stream-idle window, written as the binding holds
// it, 0 (the cut off) included, so the caller resolves the window first — and the server's price
// and vision opt-in beside them, and nothing else. Model stays the caller's (a bind pins the
// entry's own, a Firing the one its spec resolved), and so does EffortDialect: the Config carries
// the RANKED dialect, which the caller resolves against an observation, never the forced spelling.
func (b upstreamBinding) fillDial(cfg *apogee.Config) {
	cfg.Endpoint = b.Endpoint
	cfg.APIKey = b.APIKey
	cfg.Wire = b.Wire
	cfg.RequestExtra = b.RequestExtra
	cfg.APIPrefix = b.APIPrefix
	cfg.StreamIdleTimeout = b.StreamIdleTimeout
	cfg.Price = b.Price
	cfg.Vision = b.Vision
}

// upstreamSpec is the switch a `/server` move hands the engine, carrying the binding's dial fields
// and the price and vision opt-in only. The stream-idle window is always STATED — a non-nil
// pointer, 0 included — because the binding holds the arrived-at server's resolved window, and a
// nil would leave the retired server's standing. The caller sets the arrived-at server's name,
// description and its window, working-window, reply-cap and reserve; a move carries no model at
// all — the first beat on the new server binds one.
func (b upstreamBinding) upstreamSpec() apogee.UpstreamSpec {
	window := b.StreamIdleTimeout
	return apogee.UpstreamSpec{
		Dial: apogee.Dial{
			Endpoint:     b.Endpoint,
			APIKey:       b.APIKey,
			Wire:         b.Wire,
			RequestExtra: b.RequestExtra,
			APIPrefix:    b.APIPrefix,
		},
		StreamIdleTimeout: &window,
		Price:             b.Price,
		Vision:            b.Vision,
	}
}

// delegationTarget is a Delegation target carrying the binding's dial fields, the price and the vision opt-in only — the dial a
// routed child is built on. Its stream-idle window is always stated, upstreamSpec's reason: a nil
// would leave the child on the parent's window rather than its own server's. The caller sets the
// server's name, the model it resolved, the window and the rest; EffortDialect is the beat's ranked one (resolveDelegationTarget), never the forced
// spelling the binding holds for its Monitor.
func (b upstreamBinding) delegationTarget() apogee.DelegationTarget {
	window := b.StreamIdleTimeout
	return apogee.DelegationTarget{
		Dial: apogee.Dial{
			Endpoint:     b.Endpoint,
			APIKey:       b.APIKey,
			Wire:         b.Wire,
			RequestExtra: b.RequestExtra,
			APIPrefix:    b.APIPrefix,
		},
		StreamIdleTimeout: &window,
		Price:             b.Price,
		Vision:            b.Vision,
	}
}

// probeDial sets the dial fields `apogee probe` discovers with: the endpoint, the key and the
// Monitor's own options (monitorOptions) — the wire, folded the way the Monitor folds it, the API
// prefix the models probe asks under and the forced dialect — so the probe dials the server exactly
// as a session's Monitor does. A probe sends no body, so request-extra is not among them.
func (b upstreamBinding) probeDial(in *probe.Inputs) {
	in.Endpoint = b.Endpoint
	in.APIKey = b.APIKey
	in.Dial = b.monitorOptions()
}

// labelDiscovery is the binding `apogee probe model` asks for the server's active model with: every
// dial fact kept, Model cleared because the label is what the call is asking for, and RequestExtra
// cleared because a discovery GET sends no body to merge it into. It copies the binding rather than
// naming the fields it keeps, so a dial fact added later reaches the label discovery by default.
func (b upstreamBinding) labelDiscovery() upstreamBinding {
	b.Model = ""
	b.RequestExtra = ""
	return b
}
