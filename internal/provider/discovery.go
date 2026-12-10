package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/airiclenz/apogee/internal/boundedio"
)

// DiscoveryTimeout is the default bound on a discovery probe, so a hung server cannot stall
// construction; WithDiscoveryTimeout overrides it. It is sized for the hardware apogee is built
// for: a local server that is merely SATURATED — one generation slot already busy serving this
// very session — answers /v1/models late rather than not at all, and a budget tight enough to
// expire on it calls a healthy server dead. A server that answers returns immediately, so this
// budget is spent only on a failure, which is what makes a generous one free. The consequence,
// accepted deliberately: a server that is genuinely ABSENT is now reported offline later.
//
// It is exported because heartbeat.Interval DERIVES from it (twice this value), so that "a beat is
// strictly shorter than the interval" holds by construction rather than by two constants agreeing.
const DiscoveryTimeout = 30 * time.Second

// DiscoveredModel is one model the Upstream advertises. ContextWindow is 0 when the
// server does not report it.
type DiscoveredModel struct {
	ID            string
	DisplayName   string
	ContextWindow int

	// EffortSupport is what this ENTRY says about its own thinking-effort dial, read by the same
	// rule ModelInfo.EffortSupport is read by (see effortSupport) and carried per model because the
	// dial is a property of the MODEL, not of the server: a host deciding what a switch INTO a model
	// implies — the TUI clearing a session effort override the target rules out (ADR 0060 D8) — must
	// judge against the model it is switching to, and only this field can answer for a model that is
	// not the active one.
	//
	// The zero value is both "no dial" and "no tell to read", exactly as on ModelInfo: an entry
	// whose `reasoning` object is absent or carries no recognised shape says nothing, and a caller
	// must treat that as unknown rather than as a refusal. The /props chat template is deliberately NOT folded in here — it describes the
	// one model the server has LOADED, so it can only answer for the active one.
	EffortSupport EffortSupport
}

// HintResolution records HOW discovery resolved the configured model id (the hint) against
// the advertised list. It is an observation, not a decision: a caller reads it to explain the
// outcome — a non-exact grade is what a startup notice reports — without re-deriving the match.
type HintResolution string

const (
	// HintFirstAdvertised: nothing was configured, so the first advertised model is active.
	HintFirstAdvertised HintResolution = "first-advertised"
	// HintExact: the configured id is advertised verbatim.
	HintExact HintResolution = "exact"
	// HintBaseSlug: the configured id is not advertised but the part before its first ':'
	// is — a variant slug such as "vendor/model:exacto". The FULL configured id stays
	// active; only the context window comes from the base entry.
	HintBaseSlug HintResolution = "base-slug"
	// HintTrusted: the configured id is not advertised and no base entry matched either, so
	// it is used as configured with an unknown (0) context window.
	HintTrusted HintResolution = "trusted"
)

// ModelInfo is the result of discovery: every advertised model, plus the resolved active
// model and its context window. ContextWindow is the *runtime* window reported by llama.cpp
// GET /props when available (the -c/--ctx-size the server was actually launched with);
// otherwise the active model's advertised window from /v1/models (context_length, else
// meta.n_ctx_train). It is 0 when unknown — the context reducers (TDD §8 #8) fall back to a
// configured default.
type ModelInfo struct {
	AvailableModels []DiscoveredModel
	ActiveModel     string
	ContextWindow   int

	// Resolution grades how ActiveModel was reached (see HintResolution). Discover always
	// sets it; the zero value only occurs on the error returns, which carry no model.
	Resolution HintResolution

	// RuntimeContextWindow is the window llama.cpp's GET /props reported, and 0 when that
	// probe found none — a server without /props, or one that did not report n_ctx. It is
	// the same number ContextWindow then carries (the /props value overrides the advertised
	// one); it is reported separately because WHICH probe answered is itself an observation:
	// `apogee probe` states the /v1/models and /props outcomes independently, and a
	// non-zero value here is what makes a server identifiable as llama.cpp-shaped.
	RuntimeContextWindow int

	// TotalSlots is the number of generation slots the same GET /props reported — the `--parallel N`
	// width the server was launched with — and 0 when that probe found none (no /props, or a server
	// that does not report the field). It rides beside RuntimeContextWindow because the two are one
	// fact seen twice: llama.cpp splits its one window into total_slots slots, so the window above is
	// PER SLOT (ADR 0024's per-slot honesty) and this is how many of them there are.
	//
	// It is the DISCOVERY half of the Parallel agents cap (ADR 0039 decision 2): a host whose server
	// entry pins no `parallel-agents:` resolves the cap from this number, and falls back to the
	// entry's default width when it is 0 — 1, strictly serial, for an unkeyed entry, 4 for a keyed
	// one. Nothing here decides that; the number is reported and the resolution belongs to whoever
	// configured the entry.
	TotalSlots int

	// EffortSupport is what the same two probes said about the ACTIVE model's thinking-effort
	// dial (ADR 0060). Like the window and the slot count it is one best-effort observation: a
	// server that advertises no tell yields the zero value — Supported false — and never an
	// error, so a caller reads "not supported" and "not detectable" the same way.
	EffortSupport EffortSupport
}

// EffortSupport records what discovery saw about the active model's thinking-effort dial: whether
// the dial exists at all, which wire dialect reaches it, and — when the server states them — the
// level vocabulary the model reports and the level it defaults to.
//
// It is detected PASSIVELY, from the two payloads discovery already fetches, never from a probe
// call (ADR 0050's rejected bind-time probe, re-affirmed by ADR 0060): llama.cpp's GET /props
// carries the chat template, and an OpenAI-shaped GET /v1/models may carry a per-model `reasoning`
// object. That object's SHAPE, never its mere presence, is the tell — more than one server writes
// the field, each meaning its own dialect (see decodeReasoning) — and an object of no recognised
// shape is no tell at all. Neither tell present is indistinguishable from a model with no dial, and
// both resolve to the zero value: Supported false, EffortDialectNone, no vocabulary, no default —
// which keeps the wire byte-identical for a caller that asks for nothing (ADR 0031).
//
// A server whose entry FORCES a dialect (WithEffortDialect) is answered from that instead, because
// the providers the key exists for advertise no tell at all: the forced value fills this same
// struct, so nothing downstream can tell a detected answer from a configured one — one channel from
// either source to the picker, the footer and the wire (ADR 0060 decision 3).
type EffortSupport struct {
	// Supported reports that the dial is usable on this model. Everything below is meaningless
	// when it is false.
	Supported bool
	// Dialect is the wire shape that reaches the dial on this server — the shape the tell that
	// was seen implies, never a guess from the model's family.
	Dialect EffortDialect
	// Efforts is the level set the server reported, and nil when the source states none: the
	// /props chat template proves a dial exists but names no vocabulary, so a caller that needs
	// a list falls back to the canonical levels itself.
	Efforts []string
	// Default is the level the server said it uses when a request names none, and "" when the
	// source states none.
	Default string
	// Mandatory reports that this model's reasoning cannot be turned off, which is why a request
	// that asks for none still comes back with a thinking pass. Like Efforts and Default it is a
	// REPORTED fact — only a source that says so sets it — and it is meaningless when Supported
	// is false. Unlike them it describes the MODEL rather than the wire shape, so a server entry
	// that FORCES a dialect carries it across unchanged; only the forced EffortDialectOff clears
	// it along with everything else (see forceEffortDialect).
	Mandatory bool
}

// Discover resolves the active model and its context window from the Upstream. It runs two
// probes under one deadline: GET /v1/models (the oracle's openai-models strategy — the
// authoritative source for the model list and the active model), then GET /props (the
// oracle's llamacpp-props strategy). When /props reports a runtime context window it
// *overrides* the model's advertised window, because /v1/models on llama.cpp reports the
// model's *training* context (meta.n_ctx_train) — often far larger than the window the
// server was actually loaded with. A non-200 or an unreachable server is an error, as is an
// empty model list when nothing is configured to fall back to; the /props probe is best-effort (a non-llama.cpp server has
// no /props, so any failure there just leaves the /v1/models value untouched). That same probe
// also reports how many generation slots the server was launched with (ModelInfo.TotalSlots).
// Both payloads are read once more for the thinking-effort tell described on EffortSupport, and a
// dialect this Client was built with (WithEffortDialect) overrides whatever they said.
//
// On the anthropic wire (WithWire) only the first probe runs — see discoverAnthropic.
func (c *Client) Discover(ctx context.Context) (ModelInfo, error) {
	deadline := c.discoveryDeadline
	if deadline <= 0 {
		deadline = DiscoveryTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()

	if c.wire == WireAnthropic {
		return c.discoverAnthropic(ctx)
	}

	info, modelsTold, err := c.discoverModels(ctx)
	if err != nil {
		return ModelInfo{}, err
	}

	runtime, slots, templateEffort := c.discoverProps(ctx)
	if runtime > 0 {
		info.setRuntimeContextWindow(runtime)
	}
	info.TotalSlots = slots
	// The /v1/models `reasoning` object wins when both tells appear: a server that advertises the
	// structured field is speaking the more specific dialect, and its own template may still
	// mention the kwarg it no longer reads. That includes the object that says NO — Splash's
	// `thinks: false` is the server's own answer for the model, so a template that mentions the
	// kwarg does not overrule it. Only an entry that told nothing falls through to the template.
	if !modelsTold {
		info.EffortSupport = templateEffort
	}
	// And a dialect the server's own entry FORCED outranks both tells: it is there precisely
	// because this provider advertises none (see WithEffortDialect). It is applied to every
	// advertised entry as well as to the active model, so a host reading the dial of a model it is
	// about to switch to can never get a different answer than it gets for the one it is on — one
	// channel from either source (ADR 0060 decision 3).
	info.EffortSupport = forceEffortDialect(c.effortDialect, info.EffortSupport)
	for i := range info.AvailableModels {
		info.AvailableModels[i].EffortSupport =
			forceEffortDialect(c.effortDialect, info.AvailableModels[i].EffortSupport)
	}
	return info, nil
}

// discoverAnthropic is Discover on the Messages wire: the one probe GET /v1/models, sent under the
// codec's own headers (`x-api-key`, `anthropic-version`) and read for the list and the active model
// exactly as the openai wire reads it — resolveHint grades the hint the same way. There is no
// /props probe, because nothing on this wire serves one: the runtime window and the slot count
// stay 0, and the context window is the `context-window:` pin's to supply one layer up. The
// payload carries no window and no effort tell either, so nothing is detected — the dial is
// IMPLIED by the wire instead (anthropicEffortSupport), on the active model and on every entry, and
// a forced `effort-dialect:` is deliberately not consulted: the config loader refuses the key on an
// anthropic entry, so there is never one to apply.
func (c *Client) discoverAnthropic(ctx context.Context) (ModelInfo, error) {
	info, _, err := c.discoverModels(ctx)
	if err != nil {
		return ModelInfo{}, err
	}
	info.EffortSupport = anthropicEffortSupport()
	for i := range info.AvailableModels {
		info.AvailableModels[i].EffortSupport = anthropicEffortSupport()
	}
	return info, nil
}

// forceEffortDialect applies a server entry's forced `effort-dialect:` over what the two payloads
// detected (ADR 0060 decision 3). A forced WIRE dialect is also a verdict — the dial exists, because
// the human who wrote the key knows this provider better than a payload that mentions nothing — so
// it declares support as well as the shape. The forced EffortDialectOff is the opposite verdict, and
// is the one place a detected dial is overruled downwards: no vocabulary, no default, nothing on the
// wire, for the server that errors on a kwarg it does not know.
//
// The detected VOCABULARY survives only when the forced dialect is the one that was detected — the
// levels a server reported describe the dial it advertised, and carrying them onto a different wire
// would offer the picker a set from a shape this server does not read. Forcing the dialect detection
// already found is therefore a no-op rather than a downgrade, which is what makes the key safe to
// leave in a file after a provider grows a tell.
//
// The detected Mandatory flag, deliberately unlike that vocabulary, survives EVERY forced wire
// dialect: that a model cannot be asked to stop thinking is a fact about the model, and rewriting
// the shape of the request does not make it false. Only the forced EffortDialectOff clears it, with
// the rest of the verdict.
//
// It is total: EffortDialectNone forces nothing (the `auto` an absent key means), and any other
// value is applied as the wire dialect it names — the config loader's enum is what refuses a word
// that names no dialect, one boundary further out.
func forceEffortDialect(forced EffortDialect, detected EffortSupport) EffortSupport {
	switch forced {
	case EffortDialectNone:
		return detected
	case EffortDialectOff:
		return EffortSupport{Dialect: EffortDialectOff}
	}
	support := EffortSupport{Supported: true, Dialect: forced, Mandatory: detected.Mandatory}
	if detected.Supported && detected.Dialect == forced {
		support.Efforts, support.Default = detected.Efforts, detected.Default
	}
	return support
}

// EffortDialectFor maps a server entry's `effort-dialect:` value onto the dialect it forces. The
// three wire names are the dialect constants' own spellings, so they map to themselves; `off` is
// the forced-unsupported verdict; and both spellings of "detect for me" — the absent key and an
// explicit `auto` — map to the zero EffortDialectNone, which forces nothing.
//
// It is total, and deliberately silent about a word it does not know: the config loader's enum
// refuses that at startup, naming the entry and the key (config.ValidateServers), so a value that
// reached here unrecognised has already been through the one boundary that can explain it to a
// human. Answering with "detect" is then the safe reading — the behaviour the file would have had
// without the key at all.
func EffortDialectFor(name string) EffortDialect {
	switch EffortDialect(name) {
	case EffortDialectKwargs, EffortDialectReasoning, EffortDialectOpenAI, EffortDialectOff:
		return EffortDialect(name)
	default:
		return EffortDialectNone
	}
}

// discoveryStatusError is the non-200 answer GET /v1/models gave. It exists so a caller can branch
// on the HTTP code — errors.As reaches the wrapped *StatusError, which is how a rate-limited list is
// told apart from a server that is genuinely down — while the rendered text still carries exactly ONE
// "apogee: " prefix: StatusError.Error() opens with that prefix itself, so wrapping it through
// fmt.Errorf("apogee: model discovery: %w") would print it twice everywhere the failure text surfaces
// (the TUI's offline note, the probe report).
type discoveryStatusError struct {
	// status is the upstream reply, carrying the code callers branch on and owning the rendering.
	status *StatusError
	// loading marks the reply as a server still loading its model (isLoadingReply): the error then
	// also matches ErrUpstreamLoading and is rendered through it rather than through status.
	loading bool
}

// ErrUpstreamLoading marks a model discovery the server answered with its "still loading the
// model" reply (llama-server's 503 loading body, see isLoadingReply). The server is up and will
// serve once the load finishes, which is a different finding from a server that refused or is
// absent. The error Discover returns for it matches this with errors.Is and still reaches the 503
// *StatusError with errors.As. The text carries no "apogee: " prefix of its own because it is
// only ever rendered inside discovery's "apogee: model discovery: " opening.
var ErrUpstreamLoading = errors.New("upstream is still loading its model (HTTP 503)")

// Error names the failing step and then renders the upstream status exactly as every other
// non-2xx surface does, with the status renderer's own "apogee: " opening dropped:
// "apogee: model discovery: upstream HTTP 429 Too Many Requests". A loading reply names the load
// instead: "apogee: model discovery: upstream is still loading its model (HTTP 503)".
func (e *discoveryStatusError) Error() string {
	if e.loading {
		return "apogee: model discovery: " + ErrUpstreamLoading.Error()
	}
	return "apogee: model discovery: " + strings.TrimPrefix(e.status.Error(), "apogee: ")
}

// Unwrap exposes the *StatusError so errors.As reaches the HTTP code the server answered with, and
// on a loading reply ErrUpstreamLoading as well, so errors.Is recognises the load.
func (e *discoveryStatusError) Unwrap() []error {
	if e.loading {
		return []error{e.status, ErrUpstreamLoading}
	}
	return []error{e.status}
}

// TransportError is a discovery failure the SERVER never saw: a refused dial, a timeout, a DNS or
// TLS failure — or a request that could not even be built. It exists so a caller can tell "nothing
// is listening there" from "something answered, and the answer was unusable": a 404, a 401, a 429
// and a body that would not decode are all replies from a box that IS up, while these are not.
// heartbeat.State.Answered is that distinction on the observation, and the unattended Drivers refuse
// a Firing on it rather than on any status code (ADR 0031's Driver parity).
//
// It carries the already-rendered failure rather than re-wording it, so the text every surface
// prints — the TUI's offline note, the probe report — is byte-identical to the text this branch
// produced before the type existed.
type TransportError struct {
	// err is the formatted failure, and the chain errors.Is reaches a context.DeadlineExceeded or a
	// net.OpError through.
	err error
}

// Error renders the wrapped failure verbatim.
func (e *TransportError) Error() string { return e.err.Error() }

// Unwrap keeps the underlying transport failure reachable by errors.Is and errors.As.
func (e *TransportError) Unwrap() error { return e.err }

// discoverModels probes GET /v1/models (the models path under the API prefix) and resolves the model list plus the active model. It is
// the one probe both wires make: the request carries the selected codec's headers (setAuth), and
// the list shape — `{data:[{id,…}]}` — is the same on both, differing only in the fields the
// entries carry (see modelsResponse). The body is decoded under the same maxResponseBodyBytes cap
// Respond applies, so an oversized list fails its decode with an error wrapping boundedio.ErrTooLarge
// rather than being buffered into memory whole. effortTold reports whether the entry describing the active
// model carried a thinking-effort tell at all — even one that says the model has no dial — which is
// what decides whether the /props template may still answer for it (see Discover).
func (c *Client) discoverModels(ctx context.Context) (info ModelInfo, effortTold bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+c.apiPath(modelsSuffix), nil)
	if err != nil {
		// A malformed base URL never reaches the wire either, so it is the same finding as a refused
		// dial: nothing answered.
		return ModelInfo{}, false, &TransportError{err: fmt.Errorf("apogee: build discovery request: %w", err)}
	}
	c.setAuth(req.Header)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return ModelInfo{}, false, &TransportError{err: fmt.Errorf("apogee: model discovery: %w", err)}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return ModelInfo{}, false, &discoveryStatusError{
			status:  &StatusError{Code: resp.StatusCode},
			loading: isLoadingReply(resp),
		}
	}

	var decoded modelsResponse
	if err := boundedio.NewJSONDecoder(resp.Body, maxResponseBodyBytes).Decode(&decoded); err != nil {
		return ModelInfo{}, false, fmt.Errorf("apogee: decode models: %w", err)
	}

	info, effortTold = decoded.toModelInfo(c.activeModel())
	// An empty list is only fatal when nothing was configured: with a hint there is still a
	// model to run (trusted as configured), and the list being empty is the server's problem
	// to report on the next completion.
	if info.ActiveModel == "" {
		return ModelInfo{}, false, errors.New("apogee: model discovery: server returned no models")
	}
	return info, effortTold, nil
}

// discoverProps probes llama.cpp's GET /props for the three facts it reports about how the server
// was launched: the runtime context window (default_generation_settings.n_ctx — the per-slot
// context), the number of generation slots (total_slots — the `--parallel N` width) and whether the
// loaded chat template exposes a thinking-effort dial (chat_template). It is best-effort: a
// non-llama.cpp server returns a non-200 or omits any of them, and any failure (including a
// cancelled context) yields the zero value for all three, so the caller keeps the /v1/models window
// and treats the slot count and the dial as unknown. It shares the caller's discovery deadline. The
// body is decoded under the maxResponseBodyBytes cap, so an oversized payload fails its decode and
// degrades to those same unknown values instead of exhausting memory.
//
// All three come out of ONE response because they are one observation: asking again would cost a
// second round trip and could straddle a restart that moved every number at once.
func (c *Client) discoverProps(ctx context.Context) (window, slots int, effort EffortSupport) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+propsPath, nil)
	if err != nil {
		return 0, 0, EffortSupport{}
	}
	c.setAuth(req.Header)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, 0, EffortSupport{}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return 0, 0, EffortSupport{}
	}

	var decoded propsResponse
	if err := boundedio.NewJSONDecoder(resp.Body, maxResponseBodyBytes).Decode(&decoded); err != nil {
		return 0, 0, EffortSupport{}
	}
	if decoded.DefaultGenerationSettings.NCtx > 0 {
		window = decoded.DefaultGenerationSettings.NCtx
	}
	if decoded.TotalSlots > 0 {
		slots = decoded.TotalSlots
	}
	return window, slots, effortFromTemplate(decoded.ChatTemplate)
}

// The two Jinja names a llama.cpp chat template reads when it exposes a thinking-effort dial. The
// server forwards `chat_template_kwargs` verbatim into the template, so a template that mentions
// either name is a template that acts on the kwargs dialect — and a template with no dial mentions
// neither.
const (
	templateEffortName   = "reasoning_effort"
	templateThinkingName = "enable_thinking"
)

// effortFromTemplate reads the /props chat template for the llama.cpp tell. A hit proves only that
// a dial EXISTS: the template text states no vocabulary and no default, so the level set and the
// default stay empty and a caller falls back to the canonical levels. A miss — including an absent
// or unparsable template — is the zero value, i.e. unsupported.
func effortFromTemplate(template string) EffortSupport {
	if !strings.Contains(template, templateEffortName) && !strings.Contains(template, templateThinkingName) {
		return EffortSupport{}
	}
	return EffortSupport{Supported: true, Dialect: EffortDialectKwargs}
}

// propsResponse is the subset of llama.cpp's GET /props payload we read: the runtime context
// window the server was launched with, reported per generation slot, how many of those slots
// there are (the `--parallel N` width — ADR 0039's discovery source for the Parallel agents cap),
// and the Jinja chat template the server loaded (the thinking-effort tell — see EffortSupport).
type propsResponse struct {
	DefaultGenerationSettings struct {
		NCtx int `json:"n_ctx"`
	} `json:"default_generation_settings"`
	TotalSlots   int    `json:"total_slots"`
	ChatTemplate string `json:"chat_template"`
}

// setRuntimeContextWindow overrides the active model's window with the authoritative runtime
// value from /props, updating both the top-level ContextWindow and the matching
// AvailableModels entry so a later model-switch reads the same number. It also records the
// value as the runtime one, so a caller can tell WHICH probe supplied the window. An active
// model that is not advertised (a base-slug or trusted resolution) matches no entry, so the
// list sync simply no-ops — the top-level window still carries the /props value.
func (info *ModelInfo) setRuntimeContextWindow(n int) {
	info.ContextWindow = n
	info.RuntimeContextWindow = n
	for i := range info.AvailableModels {
		if info.AvailableModels[i].ID == info.ActiveModel {
			info.AvailableModels[i].ContextWindow = n
			return
		}
	}
}

// modelsResponse is the /v1/models payload. context_length wins over meta.n_ctx_train for
// the context window, matching the oracle, and GitHub Copilot's
// capabilities.limits.max_context_window_tokens answers only when both are absent. The
// `capabilities` object is kept raw and read in a pass of its own (copilotContextWindow), so a
// server writing some other shape there costs only the window, never the listing. The Messages API lists its models under the same
// `data` array with `display_name` where the OpenAI shape says `name`, and none of the window or
// reasoning fields — so an anthropic list decodes through this one type and reads as models with
// no window and no tell, which on that wire is the truth (see discoverAnthropic).
type modelsResponse struct {
	Data []struct {
		ID            string `json:"id"`
		Name          string `json:"name"`
		DisplayName   string `json:"display_name"`
		ContextLength int    `json:"context_length"`
		Meta          struct {
			NCtxTrain int `json:"n_ctx_train"`
		} `json:"meta"`
		Capabilities json.RawMessage `json:"capabilities"`
		Reasoning    json.RawMessage `json:"reasoning"`
	} `json:"data"`
}

// copilotCapabilities is GitHub Copilot's shape of the per-model `capabilities` object, of which
// only the context window under `limits` is read.
type copilotCapabilities struct {
	Limits struct {
		MaxContextWindowTokens int `json:"max_context_window_tokens"`
	} `json:"limits"`
}

// copilotContextWindow reads the context window out of one entry's raw `capabilities` value, and
// is 0 when the value is absent, of another shape, or names no positive window.
func copilotContextWindow(raw json.RawMessage) int {
	if len(raw) == 0 {
		return 0
	}
	var capabilities copilotCapabilities
	if err := json.Unmarshal(raw, &capabilities); err != nil {
		return 0
	}
	return max(capabilities.Limits.MaxContextWindowTokens, 0)
}

// openRouterReasoning is OpenRouter's shape of the per-model `reasoning` object a /v1/models entry
// may carry: the level vocabulary under `supported_efforts` and the default under `default_effort`.
// Either key is the tell for OpenRouter's request dialect (see decodeReasoning); the field name
// alone is not, because other servers write a `reasoning` object of their own.
// The `mandatory` flag it may also carry — reasoning this model cannot be asked to skip, as
// https://openrouter.ai/api/v1/models reports for z-ai/glm-5.3-flash and z-ai/glm-5.3 but not for
// z-ai/glm-5.2 — is deliberately NOT a tagged field here: decodeReasoning reads it in a pass of its
// own so that a server writing something other than a boolean there costs only the flag.
type openRouterReasoning struct {
	SupportedEfforts []string `json:"supported_efforts"`
	DefaultEffort    string   `json:"default_effort"`
}

// splashReasoning is Splash's shape of the same `reasoning` object: `thinks` says whether the
// model has a dial at all, `efforts` names its levels and `default` the one it uses unasked.
// Splash reads the dial through chat_template_kwargs, never through OpenRouter's request object,
// so this shape picks EffortDialectKwargs. Thinks is a pointer because only an EXPLICIT false is
// the server saying "no dial"; an object that names levels without it still describes one.
type splashReasoning struct {
	Thinks  *bool    `json:"thinks"`
	Efforts []string `json:"efforts"`
	Default string   `json:"default"`
}

// jsonNullLiteral is the encoding of an explicit JSON null, which a raw field carries as bytes
// rather than as an absent value.
const jsonNullLiteral = "null"

// toModelInfo projects the payload onto ModelInfo, dropping id-less entries and resolving
// the active model from hint (the configured model) per resolveHint. Every advertised entry is
// read for its own thinking-effort tell per effortSupport, and the resolved active model once
// more — the same rule twice, so an entry and the active model can never disagree about the
// model they both describe. effortTold reports whether the active model's entry told anything.
func (r modelsResponse) toModelInfo(hint string) (info ModelInfo, effortTold bool) {
	var models []DiscoveredModel
	for _, m := range r.Data {
		if m.ID == "" {
			continue
		}
		contextWindow := m.ContextLength
		if contextWindow == 0 {
			contextWindow = m.Meta.NCtxTrain
		}
		if contextWindow == 0 {
			contextWindow = copilotContextWindow(m.Capabilities)
		}
		displayName := m.Name
		if displayName == "" {
			displayName = m.DisplayName
		}
		support, _ := r.effortSupport(m.ID)
		models = append(models, DiscoveredModel{
			ID:            m.ID,
			DisplayName:   displayName,
			ContextWindow: contextWindow,
			EffortSupport: support,
		})
	}

	info = ModelInfo{AvailableModels: models}
	info.ActiveModel, info.ContextWindow, info.Resolution = resolveHint(models, hint)
	info.EffortSupport, effortTold = r.effortSupport(info.ActiveModel)
	return info, effortTold
}

// effortSupport reports what the advertised entry describing the active model says about its
// thinking-effort dial. It resolves that entry the way resolveHint sources the context window — the
// exact id, else the base slug before the first ':' of a routing variant — so a variant that the
// server does not list separately inherits the base model's answer instead of reading as a model
// with no dial. told reports whether the entry carried a tell at all: no entry, or an entry whose
// `reasoning` object is absent or of no recognised shape, is the zero value with told false.
func (r modelsResponse) effortSupport(active string) (support EffortSupport, told bool) {
	support, told = r.reasoningFor(active)
	if !told {
		if base, _, hasVariant := strings.Cut(active, ":"); hasVariant {
			support, told = r.reasoningFor(base)
		}
	}
	return support, told
}

// reasoningFor reads the `reasoning` object of the entry with exactly this id per decodeReasoning,
// and reports no tell when no entry has the id. An empty id matches nothing: an id-less entry is
// dropped from the advertised list, so it must not answer for an unresolved active model either.
func (r modelsResponse) reasoningFor(id string) (support EffortSupport, told bool) {
	if id == "" {
		return EffortSupport{}, false
	}
	for _, m := range r.Data {
		if m.ID == id {
			return decodeReasoning(m.Reasoning)
		}
	}
	return EffortSupport{}, false
}

// decodeReasoning reads one entry's raw `reasoning` value for the thinking-effort tell. The KEYS
// the object carries decide what it means, because the field name is shared by servers that read
// different request dialects (ADR 0060, amended 2026-11-02):
//
//   - `supported_efforts` or `default_effort` is OpenRouter's shape: EffortDialectReasoning with that
//     vocabulary and default. It wins an object that also carries Splash's keys.
//   - otherwise `thinks`, `efforts` or `default` is Splash's shape: EffortDialectKwargs with its
//     `efforts` and `default` — or, when `thinks` is an explicit false, the zero answer, told: the
//     server has said the model has no dial, and that is final.
//   - any other object, `{}` included, states nothing and is no tell.
//
// An absent, null or malformed value is no tell either: the field is a passive tell, so a server
// that writes something unexpected there never fails the discovery that surrounds it. A key whose
// value is null counts as absent.
func decodeReasoning(raw json.RawMessage) (support EffortSupport, told bool) {
	if len(raw) == 0 || string(raw) == jsonNullLiteral {
		return EffortSupport{}, false
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		return EffortSupport{}, false
	}
	switch {
	case carriesAny(keys, "supported_efforts", "default_effort"):
		var reasoning openRouterReasoning
		if err := json.Unmarshal(raw, &reasoning); err != nil {
			return EffortSupport{}, false
		}
		return EffortSupport{
			Supported: true,
			Dialect:   EffortDialectReasoning,
			Efforts:   reasoning.SupportedEfforts,
			Default:   reasoning.DefaultEffort,
			Mandatory: reasoningMandatory(raw),
		}, true
	case carriesAny(keys, "thinks", "efforts", "default"):
		var reasoning splashReasoning
		if err := json.Unmarshal(raw, &reasoning); err != nil {
			return EffortSupport{}, false
		}
		if reasoning.Thinks != nil && !*reasoning.Thinks {
			return EffortSupport{}, true
		}
		return EffortSupport{
			Supported: true,
			Dialect:   EffortDialectKwargs,
			Efforts:   reasoning.Efforts,
			Default:   reasoning.Default,
		}, true
	}
	return EffortSupport{}, false
}

// carriesAny reports whether the decoded object carries any of these keys with a non-null value.
func carriesAny(keys map[string]json.RawMessage, names ...string) bool {
	for _, name := range names {
		if value, ok := keys[name]; ok && string(value) != jsonNullLiteral {
			return true
		}
	}
	return false
}

// reasoningMandatory reads OpenRouter's `mandatory` flag off the raw object. It is read in a pass
// of its own, and its failure is deliberately swallowed rather than returned: decoding it alongside
// the vocabulary would let a non-boolean value fail the WHOLE object, which reads as "no tell" and
// takes the dial off the menu entirely. One unexpected flag must cost the flag, never the dial.
func reasoningMandatory(raw json.RawMessage) bool {
	var flag struct {
		Mandatory bool `json:"mandatory"`
	}
	if err := json.Unmarshal(raw, &flag); err != nil {
		return false
	}
	return flag.Mandatory
}

// resolveHint resolves the configured model id against the advertised list and reports the
// active model, its context window (0 when unknown) and how the two were reached.
//
// A configured id is TRUSTED, never substituted: whenever hint is non-empty it is the active
// model verbatim, so the same hint against the same list always resolves to the same id (the
// binding observer restates the hint every heartbeat and would otherwise ping-pong). An
// advertised entry only supplies the window — either the exact entry, or, for a variant slug
// like "vendor/model:exacto", the entry for the base slug before the first ':'. An unlisted id
// is used as-is with an unknown window, which leaves the Budget inactive and every request
// bounded by a conservative assumption exactly as an advertised model with no window does, and lets a genuinely wrong id fail loud
// on the next completion instead of silently running someone else's model. Only an empty hint
// falls back to the first advertised entry.
func resolveHint(models []DiscoveredModel, hint string) (active string, window int, grade HintResolution) {
	if hint == "" {
		if len(models) == 0 {
			return "", 0, HintFirstAdvertised
		}
		return models[0].ID, models[0].ContextWindow, HintFirstAdvertised
	}
	if advertised, ok := findAdvertised(models, hint); ok {
		return hint, advertised.ContextWindow, HintExact
	}
	if base, _, hasVariant := strings.Cut(hint, ":"); hasVariant && base != "" {
		if advertised, ok := findAdvertised(models, base); ok {
			return hint, advertised.ContextWindow, HintBaseSlug
		}
	}
	return hint, 0, HintTrusted
}

// findAdvertised returns the advertised model with exactly this id.
func findAdvertised(models []DiscoveredModel, id string) (DiscoveredModel, bool) {
	for _, m := range models {
		if m.ID == id {
			return m, true
		}
	}
	return DiscoveredModel{}, false
}
