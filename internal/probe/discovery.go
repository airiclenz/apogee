package probe

import (
	"context"

	"github.com/airiclenz/apogee/internal/provider"
)

// Discovery is the outcome of the read-only probes the host report makes against the
// configured Upstream: GET <prefix>/models (the authoritative model list, on every wire; the
// entry's api-prefix, /v1 by default) and, on the openai wire only, llama.cpp's GET /props (the runtime context window). No model is called and
// nothing is generated — this is the same discovery the binary already performs at startup,
// reported instead of consumed.
//
// The zero value is "no endpoint was configured, so nothing was asked" (Attempted false), which
// is a legitimate report on an offline machine rather than a failure.
type Discovery struct {
	// Endpoint is the resolved Upstream URL the probes were sent to ("" when none is set).
	Endpoint string
	// Wire is the protocol the probes spoke (ADR 0078) — the startup entry's `wire:`, as the
	// provider client dialled with it reports it (Client.Wire). The report reads it to say which probes a wire makes: the anthropic
	// wire has no /props to ask.
	Wire provider.Wire
	// Attempted reports whether an endpoint was configured at all, distinguishing "nothing to
	// ask" from "asked and got nothing".
	Attempted bool
	// ModelsPath is the path the models probe asked — the entry's API prefix joined to /models,
	// as the provider client built it. The zero value is the default /v1/models, so a Discovery
	// any Driver assembles by hand renders the path a default entry asks.
	ModelsPath string
	// Reached reports whether GET <ModelsPath> completed and yielded a usable model list. It is
	// false both for a server that could not be dialled and for one that answered with an
	// error status or an empty list — Failure carries which, because the distinction matters
	// to the user and not to the report's structure.
	Reached bool
	// Failure is the discovery error message when Reached is false, and "" otherwise.
	Failure string
	// Models are the advertised model ids, in the order the server listed them.
	Models []string
	// ActiveModel is the model the Upstream resolves to with no model pinned — the first
	// advertised one (provider.Discover's rule).
	ActiveModel string
	// ContextWindow is the active model's window in tokens, 0 when unknown.
	ContextWindow int
	// RuntimeContextWindow is the window llama.cpp's GET /props reported, 0 when that probe
	// found none. Non-zero is the llama.cpp-shaped server; zero with Reached true is the
	// bare-OpenAI-shaped one.
	RuntimeContextWindow int
}

// Discover runs the host report's Upstream probes against endpoint and reports what answered.
// An empty endpoint returns the zero Discovery (nothing to ask). It never returns an error: a
// server that is down, wrong, or not OpenAI-shaped is a FINDING of the report, not a failure of
// the command — `apogee probe` exists precisely to be run on a machine where something is
// wrong. The probes go through the same provider client the session uses (bounded by that
// package's discovery timeout), so the report cannot describe a discovery the binary would not
// actually perform.
//
// apiKey is the upstream API key ("" ⇒ no key header, the keyless local default), sent in the
// wire's own spelling — a bearer token on the openai wire, `x-api-key` on the anthropic one. It
// is carried for the same reason the session and the heartbeat carry it: a keyed server rejects
// an unauthenticated GET <prefix>/models, so a probe that omitted the key would report a 401 the
// binary itself would never have hit. The value is used and never kept — Discovery has no
// field for it; only the host report's presence line says it exists.
//
// dial is the rest of the entry's dial facts as provider options — its wire, its API prefix and
// whatever else a session's Monitor is dialled with — applied after the key, so the report cannot
// describe a discovery the binary would not perform: an anthropic entry is asked under its own
// headers and never for a /props, and the models probe asks under the entry's `api-prefix:`
// (provider.WithAPIPrefix's rule: "" is /v1, "/" is none) while /props stays at the root. The
// client is built with an empty model hint, as the startup discovery is; Discovery.Wire and
// Discovery.ModelsPath are read back from it, so the report names the wire spoken and the path
// asked rather than re-deriving them from the options. A new dial fact therefore reaches the
// probe as one more option, never as a new parameter here.
func Discover(ctx context.Context, endpoint, apiKey string, dial ...provider.Option) Discovery {
	if endpoint == "" {
		return Discovery{}
	}
	client := provider.NewClient(endpoint, "", append([]provider.Option{provider.WithAPIKey(apiKey)}, dial...)...)
	d := Discovery{Endpoint: endpoint, Wire: client.Wire(), Attempted: true, ModelsPath: client.ModelsPath()}

	info, err := client.Discover(ctx)
	if err != nil {
		d.Failure = err.Error()
		return d
	}

	d.Reached = true
	d.ActiveModel = info.ActiveModel
	d.ContextWindow = info.ContextWindow
	d.RuntimeContextWindow = info.RuntimeContextWindow
	d.Models = make([]string, 0, len(info.AvailableModels))
	for _, m := range info.AvailableModels {
		d.Models = append(d.Models, m.ID)
	}
	return d
}
