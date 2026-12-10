// Package heartbeat observes the Upstream on a named cadence: every Interval it asks the
// server which model it is serving, in which context window, and what else it advertises,
// and reports the answer as a Beat — every OfflineInterval instead while its caller holds the
// server offline, so a server that comes back is noticed within seconds.
//
// It is deliberately NOT a probe. `apogee probe` (ADR 0021) diagnoses ONCE, on demand, and
// prints a report a human reads — the glossary is explicit that it "diagnoses, it does not
// monitor". The heartbeat is the monitoring half nothing owned before: it runs unasked for
// the life of a session — and at once, outside its cadence, when a send refused offline asks
// its caller to check the server now — and its output is consumed (upstream display, offline state, and
// the rebind that follows an observed model change), never printed as a report. Two nouns,
// two jobs — a probe answers "what can this machine and this model do?", a beat answers "is
// the server still there, and is it still serving the model I am bound to?".
//
// A beat is never an error: an unreachable server is a FINDING, not a failure (the same
// posture as probe.Discover), because "the server stopped answering" is exactly the
// observation the caller needs in order to say so.
package heartbeat

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/notice"
	"github.com/airiclenz/apogee/internal/provider"
)

// Interval is the monitor's cadence. It is a named constant, not a config key — and it is
// DERIVED rather than stated: twice provider.DiscoveryTimeout, the bound on the probe each beat
// makes. That is what keeps a beat strictly shorter than the interval BY CONSTRUCTION — no pair of
// independently written constants can drift into overlapping beats — and the caller re-arms only
// from a landed beat, so beats can never overlap either way.
//
// This supersedes ADR 0024's recorded ten-second cadence: that cadence was weighed against a
// five-second probe budget, and the budget is now sized for a saturated local server, so the
// cadence follows it rather than being restated beside it.
//
// It is the ONLINE cadence: while its caller holds the server offline the chain runs on
// OfflineInterval instead.
const Interval = 2 * provider.DiscoveryTimeout

// OfflineInterval is the cadence while the caller holds the server offline: a named constant, not
// a config key, short so that a server that comes back is noticed within seconds rather than on the
// next Interval. Unlike Interval it is free to be SHORTER than provider.DiscoveryTimeout, because
// overlap is ruled out by the re-arm rather than by the gap: the caller arms the next beat only
// from a LANDED one (ADR 0024 D2), so a beat that spends its whole discovery budget simply delays
// the next one, and an offline server is re-checked at most once per landed beat.
const OfflineInterval = 10 * time.Second

// ModelSummary is one model the Upstream advertises through GET /v1/models. The list travels
// on every Beat so a caller can hold the current offering in state — the data layer the TUI's
// /model picker derives its rows from, so a beat landing under an open picker refreshes them.
type ModelSummary struct {
	// ID is the model id to send on the wire.
	ID string
	// DisplayName is the server's human label, "" when it reports none.
	DisplayName string
	// ContextWindow is the model's window in tokens, 0 when the server does not report it.
	ContextWindow int
	// EffortSupport is what THIS model's advertised entry said about its own thinking-effort dial
	// (provider.DiscoveredModel.EffortSupport), and the zero value when it said nothing. It rides
	// the offering rather than only the beat's active model because a host acting on a `/model`
	// pick decides against the model it is picking INTO — the session effort override a target
	// rules out is cleared at the pick, without waiting a beat to be told (ADR 0060 D8). It is
	// spelled in the domain's words (effortSupportOf), so a reader never needs the provider package.
	EffortSupport domain.EffortSupport
}

// State is the one verdict a beat reaches about the server, classified once by Monitor.Beat from
// what the model-list discovery returned. It ranks how far the server got toward serving, from
// nothing answering at all to a usable model list, so a consumer reads the verdict rather than
// re-deriving it from a status code or the failure text. The zero value is Absent: a Beat nobody
// observed — the zero Beat an unbound session's beat source hands back — claims no server.
type State int

const (
	// Absent is a beat nothing answered: a refused dial, a timeout, a DNS or TLS failure, an address
	// that could not even be formed (provider.TransportError). It is the only State in which the
	// server gave no HTTP reply, and the zero value.
	Absent State = iota
	// Rejected is a beat the server answered with a reply that is not a usable model list and is
	// none of the named answers below: a non-200 status such as 401, 404, 500 or a plain 503, or a
	// 200 whose body would not decode. The box is present; it declined.
	Rejected
	// Throttled is a beat the server answered with HTTP 429: it is present and said "not now", which
	// says nothing about whether it would serve this session.
	Throttled
	// Loading is a beat the server answered with its "still loading the model" reply
	// (provider.ErrUpstreamLoading): it is up and will serve once the load finishes.
	Loading
	// Up is a beat that read a usable model list: the server is serving.
	Up
)

// String names the state in lower case, the word a log line or a test failure shows.
func (s State) String() string {
	switch s {
	case Absent:
		return "absent"
	case Rejected:
		return "rejected"
	case Throttled:
		return "throttled"
	case Loading:
		return "loading"
	case Up:
		return "up"
	default:
		return fmt.Sprintf("State(%d)", int(s))
	}
}

// Answered reports that the server returned an HTTP reply of any kind, which is every State but
// Absent. It is the liveness half of the verdict: an unattended Driver refuses a Firing only on a
// server that did not answer, never on one that answered with something it cannot judge.
func (s State) Answered() bool {
	return s != Absent
}

// Beat is one observation of the Upstream. It is never accompanied by an error: an
// unreachable or wrong-shaped server sets Reachable false and explains itself in Failure,
// because that is a finding about the server rather than a fault of the observation.
//
// State is the one verdict a consumer reads about the server; the flags beside it are the raw
// facts it is classified from.
type Beat struct {
	// State is the beat's verdict about the server (see State), set by Monitor.Beat on every beat.
	State State
	// Reachable reports whether GET /v1/models answered with a usable model list.
	Reachable bool
	// Failure says why the server could not be read, and is "" when Reachable.
	Failure string
	// Throttled reports that the model list came back HTTP 429: the server ANSWERED, it just would
	// not answer THIS question now. Reachable stays false and Failure keeps the text — a throttled
	// list is no more a usable model list than a timed-out one — but the distinction is there for an
	// observer that treats a rate-limited probe as silence rather than as a verdict about the
	// server (cmd/apogee's Sub-agent routing). Nothing else reads it, and false is the safe default:
	// an observer that ignores the field behaves exactly as it did before the field existed.
	Throttled bool
	// Answered reports that the server returned an HTTP response of ANY kind — a 200 whose body
	// would not decode, a 401, a 404, a 500, a 429 — and is false only when nothing answered at
	// all: a refused dial, a timeout, a DNS or TLS failure, an address that could not even be
	// formed (provider.TransportError). It is the LIVENESS half of an observation, which Reachable
	// deliberately is not: Reachable says "this server handed me a usable model list", and a box
	// that is up but answering 401 fails that while being perfectly present.
	//
	// It exists because the unattended Drivers must refuse a Firing before spending a prompt on a
	// server that is not there, and must NOT refuse one over an auth or rate-limit answer they
	// cannot judge — a 429 is the server saying "not now", not "not here". Nothing else reads it,
	// and false is the safe default for the zero Beat: an observer that ignores the field behaves
	// exactly as it did before the field existed.
	Answered bool
	// ActiveModel is the model the Upstream resolves to — the monitor's hint whenever one is
	// configured, trusted verbatim even when the server does not advertise it (provider.Discover's
	// rule), and the first model advertised only when no hint is configured.
	ActiveModel string
	// ContextWindow is the active model's window in tokens, 0 when unknown. It is llama.cpp's
	// runtime window from GET /props when that probe answered, which overrides the advertised
	// one (provider.Discover's rule: /v1/models reports the model's TRAINING context).
	ContextWindow int
	// TotalSlots is how many generation slots the same /props probe reported — the `--parallel N`
	// width the server was launched with — and 0 when it reported none. It rides the beat for the
	// window's own reason: the width is a property of the SERVER, it can move under a session when
	// the operator restarts that server, and the caller re-resolves the Parallel agents cap from it
	// at the next boundary (ADR 0039 decision 2, ADR 0024's rebind). One more field on the
	// observation that already lands every Interval, never a probe of its own.
	TotalSlots int
	// EffortSupport is what the same discovery saw about the ACTIVE model's thinking-effort dial
	// (ADR 0060): whether the dial exists, which wire dialect reaches it, and the vocabulary and
	// default the server stated. Like TotalSlots it is a property of the BINDING rather than of the
	// launch — a rebind, or an operator swapping the model under a running server, moves it — so it
	// is re-observed every Interval on the beat that already lands, never probed for on its own.
	// Only the host acts on it (the /effort menu entry, the footer segment and the picker's rows);
	// the zero value is both "no dial" and "no tell to read", and changes no behaviour. It is
	// spelled in the domain's words (effortSupportOf), so a reader never needs the provider package.
	EffortSupport domain.EffortSupport
	// AvailableModels is every advertised model, in the order the server listed them.
	AvailableModels []ModelSummary
	// Resolution grades HOW discovery reached ActiveModel — advertised verbatim, matched on the
	// base slug of a variant hint, trusted as configured, or the first advertised model when
	// nothing is configured (provider.HintResolution). It rides the beat because only discovery
	// can say it and only the host can act on it: a hint is now trusted rather than substituted,
	// so a non-exact grade is what a host's "not advertised" notice is emitted from, without the
	// host re-deriving the match against AvailableModels.
	Resolution provider.HintResolution
}

// Monitor is the production beat source: one provider client, beaten on demand by whoever
// owns the cadence. It holds no per-beat state, so a beat is safe to run from a goroutine.
type Monitor struct {
	client *provider.Client
}

// NewMonitor builds the Monitor for the Upstream at endpoint. modelHint is the config-pinned
// model id, "" when nothing is pinned. A pinned id is the beat's ActiveModel as configured
// (ADR 0085, amending ADR 0024 §6): an exact or base-slug match on /v1/models supplies only
// its window, and an id the server does not list is still reported verbatim with the window
// unknown (Resolution says which) — never replaced by another advertised model. Only an
// empty hint takes the server's first advertised model.
//
// apiKey is the upstream bearer token ("" on a keyless local server, which sends no auth
// header at all). It rides every beat, because a keyed server answers /v1/models with 401
// just as readily as it answers a chat call: a monitor without the key would report the
// Upstream permanently unreachable while the session talks to it perfectly well.
//
// A Monitor is per-SERVER: the endpoint and the key it is built with hold for its whole life,
// because moving a session to another server (the host's `/server` switch) swaps the whole
// Monitor rather than mutating one — the composition root holds the current one and replaces
// it, mirroring provider.Client's own "switching servers means a new Client" contract. What
// DOES move within a Monitor's life is only the discovery hint, through SetModel below, which
// is a property of the binding and not of the server.
//
// opts are per-server provider options the caller states about THIS server, applied after the key:
// the composition root passes the entry's forced thinking-effort dialect that way
// (provider.WithEffortDialect), so what the beat reports about the dial is what the file said for a
// provider that advertises nothing (ADR 0060 decision 3), and the entry's API prefix
// (provider.WithAPIPrefix), so a server whose API has no /v1 is asked for its models where it
// serves them. They are options rather than parameters because they are all per-server facts of
// the same class — one variadic tail absorbs the next one without moving every caller — and
// because the Monitor itself has no opinion on any of them: it hands them to the one client it
// owns and reads the beat that comes back.
func NewMonitor(endpoint, modelHint, apiKey string, opts ...provider.Option) *Monitor {
	return &Monitor{client: provider.NewClient(endpoint, modelHint,
		append([]provider.Option{provider.WithAPIKey(apiKey)}, opts...)...)}
}

// SetModel moves the discovery hint to model. The hint is a property of the BINDING, not of
// the launch: the host re-states it whenever a rebind commits — a user-driven pick and a
// heartbeat-observed change alike, the latter a no-op restatement of what the beat just said —
// so discovery keeps resolving the model the session actually runs rather than the one config
// named at launch. Without that, a multi-model server still serving the configured id would
// resolve it on the next beat and the rebind orchestration would dutifully bind back to it,
// undoing the switch seconds after it landed.
//
// It never touches the endpoint, honouring provider.Client's own contract that switching
// servers means a new Client rather than a mutated one. It is safe to call while a beat is in
// flight: the client guards that field for exactly this concurrent use.
func (m *Monitor) SetModel(model string) {
	m.client.SetModel(model)
}

// Beat performs one observation and reports what answered. It never returns an error (see
// Beat) and is bounded by the provider package's discovery timeout as well as by ctx, so a
// hung server cannot outlive the interval.
func (m *Monitor) Beat(ctx context.Context) Beat {
	info, err := m.client.Discover(ctx)
	if err != nil {
		// A 429 is singled out on the observation rather than left for every caller to re-derive by
		// string-matching the failure text: the code is a fact the probe HAS, and reading it back
		// out of a sentence is the sort of thing that breaks the day the sentence is reworded.
		var status *provider.StatusError
		throttled := errors.As(err, &status) && status.Code == http.StatusTooManyRequests
		// Answered is the negation of ONE named class rather than a list of the failures that count
		// as a reply: discovery labels the failures that never reached the server, so everything
		// else — every status code, and a reply whose body would not decode — is a box that spoke.
		var transport *provider.TransportError
		return Beat{
			State:     failedState(err),
			Failure:   beatFailure(err),
			Throttled: throttled,
			Answered:  !errors.As(err, &transport),
		}
	}

	beat := Beat{
		State:           Up,
		Reachable:       true,
		Answered:        true,
		ActiveModel:     info.ActiveModel,
		ContextWindow:   info.ContextWindow,
		TotalSlots:      info.TotalSlots,
		EffortSupport:   effortSupportOf(info.EffortSupport),
		Resolution:      info.Resolution,
		AvailableModels: make([]ModelSummary, 0, len(info.AvailableModels)),
	}
	for _, model := range info.AvailableModels {
		beat.AvailableModels = append(beat.AvailableModels, ModelSummary{
			ID:            model.ID,
			DisplayName:   model.DisplayName,
			ContextWindow: model.ContextWindow,
			EffortSupport: effortSupportOf(model.EffortSupport),
		})
	}
	return beat
}

// failedState classifies a failed discovery into the beat's State. A failure the server never saw
// is Absent; of the replies, the loading one and the 429 are named, and every other reply — any
// other status, a body that would not decode — is Rejected. The transport check comes first
// because it is the one class that is not a reply at all.
func failedState(err error) State {
	var transport *provider.TransportError
	if errors.As(err, &transport) {
		return Absent
	}
	if errors.Is(err, provider.ErrUpstreamLoading) {
		return Loading
	}
	var status *provider.StatusError
	if errors.As(err, &status) && status.Code == http.StatusTooManyRequests {
		return Throttled
	}
	return Rejected
}

// effortSupportOf converts discovery's view of an effort dial into the domain's spelling — the one
// place a Beat's provider observation crosses into domain.EffortSupport (ADR 0010: provider holds no
// domain import, so the conversion lives on this side). Every field carries across unchanged; the
// reported vocabulary is copied, so the beat shares no backing array with the discovery result.
func effortSupportOf(support provider.EffortSupport) domain.EffortSupport {
	return domain.EffortSupport{
		Supported: support.Supported,
		Dialect:   effortDialectOf(support.Dialect),
		Efforts:   slices.Clone(support.Efforts),
		Default:   support.Default,
		Mandatory: support.Mandatory,
	}
}

// effortDialectOf maps a provider effort dialect onto the domain's vocabulary. It is TOTAL: anything
// outside the named dialects maps to the zero domain.EffortDialectNone, so the value it yields is
// always one domain.EffortDialect.Valid recognises.
func effortDialectOf(dialect provider.EffortDialect) domain.EffortDialect {
	switch dialect {
	case provider.EffortDialectKwargs, provider.EffortDialectReasoning,
		provider.EffortDialectOpenAI, provider.EffortDialectOff:
		return domain.EffortDialect(dialect)
	default:
		return domain.EffortDialectNone
	}
}

// beatFailure words a failed discovery for Beat.Failure. A host name that did not resolve is named
// as such — a bare `lookup … no such host` behind "server offline" reads as a dead box, when it is
// the NAME that failed. A cancelled or timed-out lookup is a *net.DNSError too, one that unwraps to
// the context error; it keeps its raw text, whose context reason callers rely on. Every other
// failure is carried verbatim.
func beatFailure(err error) string {
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		return notice.UnresolvedHost(dnsErr.Name)
	}
	return err.Error()
}
