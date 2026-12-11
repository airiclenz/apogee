package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/airiclenz/apogee"
	"github.com/airiclenz/apogee/internal/config"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/format"
	"github.com/airiclenz/apogee/internal/heartbeat"
	"github.com/airiclenz/apogee/internal/provider"
	"github.com/airiclenz/apogee/internal/tui"
)

// upstreamHolder owns the CURRENT heartbeat Monitor and is the reason a server switch needs no new
// seam on the renderer's side: [tui.ServerHost.Beat] keeps its one signature and is wired to the
// holder's Beat, so swapping which server is observed is a composition-root move the TUI never sees
// (ADR 0024's two seams, split by job). A Monitor is per-SERVER — it holds the endpoint and the key
// it was built with — so a switch replaces the whole Monitor rather than mutating one, honouring
// provider.Client's own "switching servers means a new Client" contract all the way up.
//
// The mutex guards the pointer alone. Beat is called from the TUI's beat Cmd goroutine while Swap
// and SetModel are driven from the Update loop, so the field is genuinely shared; the observation
// itself runs OUTSIDE the lock, because a beat is a network call that can take seconds and holding
// the lock across it would stall the Update goroutine's next swap behind a server that stopped
// answering. A swap mid-beat is therefore possible and safe by design: the in-flight beat lands
// carrying the retired heartbeat generation, which the TUI's generation guard makes inert.
//
// It also remembers the endpoint the current Monitor observes, because a Monitor deliberately does
// not expose one (it is per-server and immutable) and something at the composition root has to be
// able to answer "which server is this session on RIGHT NOW". A profile load asks exactly that, to decide
// whether the profile it just activated is already the session's server or somewhere else (ADR 0029
// D2) — and the endpoint of the entry the session launched on is the wrong answer the moment a
// `/server` switch has moved.
//
// The key and the bound model ride along for the same reason, and answer the same question one step
// further: an out-of-band call the composition root makes on the session's behalf — the session
// naming completion (title.go) is the only one — has to be built against the Upstream the session is
// on now, with the model it is now bound to and the credential that server takes. Keeping all three
// in the one place a switch already moves is what stops a second, quietly divergent notion of "the
// current Upstream" from growing beside this one.
type upstreamHolder struct {
	mu sync.Mutex
	// binding is the bound entry's dial facts, held as the one value they are (ADR 0083 §4 as
	// amended 2026-09-30), so a new dial key reaches the holder through domain.Dial alone.
	binding upstreamBinding
	monitor *heartbeat.Monitor
}

// upstreamBinding is everything a fresh call to this session's Upstream must be built from: where it
// is, which model it is bound to, and the key that opens it. It is a snapshot taken under the
// holder's lock and never a live view, so a caller cannot read an endpoint from before a switch
// against a key from after it.
//
// Model is empty when nothing is bound — a cold start before the first beat, or the gap a switch
// opens (the switch UNBINDS the model, the same clearing the session record's stamped model takes).
// A request built on an empty model leaves the field to the server, which is the honest reading of
// "we do not yet know what this server is serving".
//
// Wire is the protocol family the server at Endpoint speaks — the bound entry's `wire:` key (ADR
// 0078), carried as the string the config spells so a client built from this binding dials it
// through provider.WireFor. It moves with the endpoint and key for their reason: a wire is a fact
// about the server, and a naming call built on the new endpoint under the old wire would speak the
// wrong protocol to the right box.
//
// The binding is an entry's DIAL FACTS (ADR 0083 §4 as amended 2026-09-30): the facts a connection
// to the server is dialled from, none of them observed. It builds the Client and the heartbeat
// Monitor itself (dial.go), so a new dial key is a domain.Dial field plus that file.
type upstreamBinding struct {
	// Dial is the entry's five dial facts — endpoint, key, wire, `request-extra:` and
	// `api-prefix:` — as the engine spells them (domain.Dial, whose fields say what each means).
	// Every Client and Monitor built from the binding dials from them and every engine projection
	// copies them whole (dial.go). Here RequestExtra is the entry's passthrough as canonical JSON
	// (ADR 0085), "" for an entry that names none, and APIPrefix is the entry's own spelling, never
	// resolved: "" for the default `/v1` and `/` for none, so the zero binding dials `/v1` as it
	// always has. All strings, so the binding stays comparable.
	domain.Dial
	Model string
	// StreamIdleTimeout is how long a stream from this server may sit silent before the engine's
	// Client cuts it (domain.Config.StreamIdleTimeout): the entry's own `stream-idle-timeout:` over
	// the root key, RESOLVED — a plain value, 0 being the cut turned off. bindingOfEntry leaves it 0
	// and the caller projecting the binding to the engine sets it (dial.go). Only the engine
	// projections read it; the host-built Client and Monitor keep the provider's default.
	StreamIdleTimeout time.Duration
	// EffortDialect is the entry's forced `effort-dialect:` in the config's spelling (ADR 0060
	// decision 3), "" for an entry that forces none and for a source that carries no forced
	// spelling at all (bindingOfTarget, bindingOfConfig). Only the Monitor reads it: a forced
	// dialect is a verdict over what discovery detected, and the ranked dialect a request is
	// encoded in is the caller's, resolved against an observation.
	EffortDialect string
	// Price is the entry's `price:` as the engine prices a call by (priceOfEntry, ADR 0093), the
	// unpriced zero for an entry that states none. It is the binding's one field that is not a dial
	// fact — nothing dialled from the binding reads it — and it rides here so every engine projection
	// of the binding carries the price of the server it dials (dial.go). A value, so the binding
	// stays comparable.
	Price domain.ServerPrice
	// Vision is the entry's `vision:` opt-in to image input (domain.Config.Vision). Like Price it is
	// not a dial fact — nothing dialled from the binding reads it — and it rides here so every engine
	// projection carries whether the server it dials accepts images.
	Vision bool
}

// newUpstreamHolder builds the holder EMPTY: no Monitor, no binding, nothing to observe. The
// composition root's bind step fills it (Bind below) the moment a server is determined — before the
// TUI starts on the ordinary path, or on the first pick when the session started pre-bound (ADR
// 0036 decision 3) — which is why the holder has to exist before the engine does: every per-server
// seam is a closure over THIS pointer, and closing over one that a bind could replace would leave
// half the wiring watching a holder nobody fills.
func newUpstreamHolder() *upstreamHolder {
	return &upstreamHolder{}
}

// Bind installs the Monitor for the server the session is now on, together with the binding it
// observes: the bound entry's dial facts — the endpoint, the resolved key, that server's discovery
// hint (empty when the entry pins no model, where the first beat binds one), the wire it speaks (the
// entry's `wire:` key, ADR 0078), its `request-extra:` passthrough (ADR 0085) and its forced effort
// dialect. It is how a Monitor first ARRIVES — Swap below is the same write for a session that
// already had one — so it is the single writer of the binding and the Monitor, and the two move
// together under one lock.
func (h *upstreamHolder) Bind(binding upstreamBinding, monitor *heartbeat.Monitor) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.binding = binding
	h.monitor = monitor
}

// Beat observes whichever Upstream is current when the beat starts. It is the value wired into
// [tui.ServerHost.Beat], so the TUI's unchanged one-beat-per-Interval cadence follows the session
// across a server switch without knowing one happened.
//
// With nothing bound yet there is nothing to observe, and the zero Beat is what that says: no
// server was reached because none was asked. The seam stays wired across the pre-bound state rather
// than appearing with the first binding, so the cadence the TUI started is the cadence that
// observes the server the human picks.
func (h *upstreamHolder) Beat(ctx context.Context) heartbeat.Beat {
	monitor := h.current()
	if monitor == nil {
		return heartbeat.Beat{}
	}
	return monitor.Beat(ctx)
}

// SetModel moves the current Monitor's discovery hint AND records the model as bound — the
// composition root's rebind closure calls it whenever a rebind commits, so discovery keeps resolving
// the model the session actually runs (heartbeat.Monitor.SetModel) and an out-of-band call built
// from Binding names that same model. The hint and the binding are one value here because a rebind
// is precisely the moment the two become the same fact. A hint stated against a Monitor that has
// since been retired is harmless: it dies with that Monitor, and the new server's own hint came in
// with it.
//
// With nothing bound there is no Monitor to state the hint against; the binding is still recorded,
// so a bind that follows carries it. (The rebind closure cannot reach here unbound — the engine
// refuses first — so this is a backstop, not a path.)
func (h *upstreamHolder) SetModel(model string) {
	h.mu.Lock()
	h.binding.Model = model
	monitor := h.monitor
	h.mu.Unlock()
	if monitor != nil {
		monitor.SetModel(model)
	}
}

// Swap makes monitor — observing binding's server — the one subsequent beats observe. It is
// called once a switch has already COMMITTED in the engine (Agent.SwitchUpstream), so there is no
// failure to unwind: from the next beat on, the display observes the server the wire is actually
// pointed at. The binding and the Monitor move together under one lock, so no reader can see a
// Monitor paired with the endpoint it is not observing, or an endpoint paired with another server's
// key.
//
// The bound model is CLEARED whatever binding.Model says, for the same reason the session record's
// stamped model is: a switch unbinds the model, and until the new server's first beat rebinds one,
// claiming the old server's model would be a claim about a server this session no longer talks to.
func (h *upstreamHolder) Swap(binding upstreamBinding, monitor *heartbeat.Monitor) {
	binding.Model = ""
	h.Bind(binding, monitor)
}

// Endpoint reports the Upstream the session is on right now — the launch endpoint until a move
// replaces it. It is the question a profile load asks before deciding whether it has to follow the
// profile it just activated.
func (h *upstreamHolder) Endpoint() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.binding.Endpoint
}

// Binding snapshots the current Upstream binding for a caller that must ACT on it rather than
// observe it — build a client against it, dial it, or resolve the config that is keyed on it. Every
// consumer reads it at CALL time for the one reason: that is what follows a `/server` switch and a
// rebind without a seam of its own.
//
//   - the session-naming call (title.go) constructs a fresh provider.Client per call from all three
//     fields, and the delegation-naming call (naming.go) does the same for a child that is not
//     routed away from this session's own server (ADR 0068);
//   - the rebind closure (wire.go) hands it to liveSettings.rebindInputs, so the per-model
//     resolution keys on the server the session is on NOW rather than on the launch endpoint;
//   - a scheduled Firing (schedule.go) takes BOTH halves of its upstream from it — the wire it
//     dials and the endpoint that same resolution keys on;
//   - the settings applier's rideTheRebind (wire.go) reads Model alone, to name the model a
//     committed `/settings` edit has to be re-resolved for;
//   - the `/settings` prompt-editor seed (wire_options.go) reads Model alone, because what that
//     editor opens with follows the live prompt resolution, which the bound model keys.
func (h *upstreamHolder) Binding() upstreamBinding {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.binding
}

// current reads the live Monitor under the mutex and hands it back, so callers hold the lock for a
// pointer read rather than for whatever they then do with it (see the type's note on Beat).
func (h *upstreamHolder) current() *heartbeat.Monitor {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.monitor
}

// ----------------------------------------------------------------------------
// The shared move (ADR 0028's switch and ADR 0029's follow-the-profile)
// ----------------------------------------------------------------------------

// upstreamSwitcher is the engine mutation a move performs, named as the ONE method it needs so the
// fold below is exercisable without constructing an Agent. Satisfied by *apogee.Agent.
type upstreamSwitcher interface {
	SwitchUpstream(apogee.UpstreamSpec) error
}

// modelStamper is the session-metadata half of the same move: the model id stamped on saved records,
// and the model and context window a live Event journal's opening frame names, which a move CLEARS
// because it unbinds the model. Satisfied by *sessionHost.
type modelStamper interface {
	SetModel(model string, window int)
}

// sessionMover is the shared core of every move to another Upstream: `/server`'s explicit switch
// (ADR 0028) and a profile load's follow-the-profile (ADR 0029 D2) do exactly the same three things in
// exactly the same order, so they do them through one function rather than two copies free to drift
// apart. What differs between the two callers is only the four values move takes.
//
// It holds the collaborators rather than closing over them so the fold can be driven directly in a
// test, which is what makes the launcher seams built on it testable without a live server.
type sessionMover struct {
	agent  upstreamSwitcher
	holder *upstreamHolder
	host   modelStamper
	// keys resolves the key SOURCE the entry names into the token this move sends. It is the run's
	// one resolver, so switching back to a server this session has already been on costs no second
	// run of its command — and moving to one it has not yet touched is the first use of that
	// entry's source, which is precisely when design call 2 says it should run.
	keys *config.KeyResolver
	// live is the composition root's mutable settings holder, read for the top-level `context-window:`
	// pin at MOVE time rather than captured at launch: that pin survives a move, and since ADR 0037 a
	// `/settings` edit can have changed it since the session started. It is WRITTEN at the same moment
	// with the entry's own `context-window:` pin (followEntry), which is what keeps the new server's
	// window standing past the first beat's rebind instead of for the seconds until it.
	live *liveSettings
	// caps is the session's Parallel agents cap; a move is an arrival, so it re-follows here, after
	// the engine switch succeeded. It is REQUIRED: every construction of a sessionMover supplies one,
	// so the fold carries no nil guard and no arrival can quietly skip the follow.
	caps *parallelAgentsCap
	// fallback is the session seat's Server fallback (ADR 0105). A human move retires the resolver
	// it holds (sessionFallback.rearm), so the next fault answers from the list of the entry the human
	// moved to; it is also where fallover reads the landing it follows. nil — a mover built without
	// one — rearms nothing and follows nothing.
	fallback *sessionFallback
}

// move re-points the whole session at entry and reports what the display should adopt.
//
// It takes a ServerEntry for the reason serverBinder.bind does: arriving on a server is ONE input
// shape whichever way the session arrives, so the pins that ride the entry — its `context-window:`,
// its `max-output-tokens:` and its `response-reserve:` share of the first — reach the engine here
// exactly as they reach it at a bind, rather
// than being dropped because a move happened to be spelled as four loose strings. entry.Name is what
// the footer will call the server (a `servers:` entry's name for a switch, the profile name for a
// load) and entry.Model is that server's discovery hint, which for a load is deliberately empty: a
// Launch profile's name is not a wire model id, and guessing one would send discovery looking for a
// model no server advertises.
//
// Order matters, and it is the order the `/server` closure established. The engine's own
// validate-then-commit switch goes FIRST, so a refusal — an Exchange still open, an endpoint the
// provider will not take — leaves the session exactly where it was. Past that call nothing can fail,
// and the follow-ups all describe the world the switch just made true: the Monitor is replaced
// whole (a Monitor is per-server, endpoint and key alike), the session's stored model is cleared,
// because the switch UNBOUND it and a Save landing in the gap before the new server's first beat must
// not claim the model of a server this session no longer talks to, the entry's window pin is
// latched, so the first beat's rebind re-resolves against the server the session is on now instead of
// binding that server's observation over the number its entry pinned, and the fan-out cap follows
// the entry the way every other arrival makes it follow (ADR 0039).
func (m sessionMover) move(entry config.ServerEntry) (tui.ServerSwitchResult, error) {
	// The key that server takes, resolved from the source its entry names and resolved FIRST, in
	// front of the engine's own validate-then-commit switch: a source that refuses is one more way
	// this move cannot be made, and it must fail like the others — with the session still on the
	// server it was on, and with a message naming the entry the user just picked (design call 4).
	apiKey, err := m.keys.Resolve(entry)
	if err != nil {
		return tui.ServerSwitchResult{}, err
	}
	// What this server bounds the session to, and the rest of the switch the engine takes, resolved
	// BEFORE anything is mutated so the engine and the display adopt one statement about one server
	// (entryUpstream, the resolution a Server fallback shares). The entry's own pins outrank the
	// top-level keys, which survive a move and are read off the live settings at MOVE time, since
	// ADR 0037 a `/settings` edit can have changed them since the session started: the window and
	// the working window, the `response-reserve:` share of the first (0 at both scopes hands the
	// split back to the engine's own built-in share) and how long a stream from that server may sit
	// silent — stated always, so the retired server's window never cuts this one's streams. The
	// reply cap is the entry's as written — an unpinned entry sends 0 and the engine derives its own
	// cap from the window (ADR 0046).
	//
	// The dial binding the spec was projected from is the one the holder's swap below takes: the
	// entry's endpoint, its key, the protocol it speaks (ADR 0078), its `request-extra:` passthrough
	// (ADR 0085), "" included, so the replacement client merges THIS server's keys and never the
	// retired one's, and its `price:` (ADR 0093), the unpriced zero included. The arrived-at server
	// rides the spec in the HUMAN's words, so the orientation block names the session seat by the
	// entry the session is on NOW (ADR 0069), with whether it is the one-run `--endpoint` row.
	spec, dial := entryUpstream(entry, apiKey, rootPins{
		contextWindow:   m.live.pin(),
		workingWindow:   m.live.workingPin(),
		responseReserve: m.live.reservePin(),
		streamIdle:      m.live.streamIdlePin(),
	})
	window := spec.MaxContextTokens
	if err := m.agent.SwitchUpstream(spec); err != nil {
		return tui.ServerSwitchResult{}, err
	}
	m.arrive(entry, dial, "", 0)
	// A move the human made puts the session on an entry of their choosing: the next fault answers
	// from that entry's own `fallback:` list, never from the one the session moved off.
	m.fallback.rearm()
	// What the display adopts: the endpoint now on the wire, the alias the footer calls it, and the
	// very window the engine was just handed, so the gauge and the Budget cannot describe different
	// servers. Unpinned at both scopes it is 0, the honest "unknown until the first beat binds one"
	// that the unbound model reads as too.
	return tui.ServerSwitchResult{
		Endpoint:      entry.Endpoint,
		HostAlias:     entry.Name,
		ContextWindow: window,
	}, nil
}

// arrive is the follow every arrival on entry shares once the engine is already on it — a `/server`
// move or a profile load after its engine switch (move), and a Server fallback the engine made
// mid-Turn (fallover): the heartbeat, the stored model, the entry's pins and the fan-out width all
// follow the server the wire is now pointed at. model and window are what the engine is bound to on
// arrival: "" and 0 for a move, which UNBINDS it until the new server's first beat, and the
// fallback's for a fallover, which bound it in the same step.
func (m sessionMover) arrive(entry config.ServerEntry, dial upstreamBinding, model string, window int) {
	// The replacement Monitor carries the new entry's forced effort dialect and its wire, the way
	// the first bind's does: both are per-server facts, so they move with the server (ADR 0060
	// decision 3, ADR 0078).
	m.holder.Swap(dial, dial.Monitor())
	if model != "" {
		// The discovery hint and the binding the out-of-band calls read, restated as a rebind's
		// commit restates them, so the next beat measures the fallback's model as "nothing new".
		m.holder.SetModel(model)
	}
	m.host.SetModel(model, window)
	m.live.followEntry(entry)
	// And how wide the session may fan out on the server it has just arrived on (ADR 0039): the new
	// entry's `parallel-agents:` pin becomes the pin and the retired server's observed slot count is
	// forgotten, because a slot count is a fact about one server. It lives HERE, in the shared fold,
	// rather than at any caller, because every arrival that is not a bind goes through it — a
	// `/server` switch, a profile load and a Server fallback alike — and one follow per arrival is
	// the whole rule. An entry that pins nothing (a profile load's does not) resolves to its default
	// width — 1 for an unkeyed server, 4 for a keyed one (config.DefaultParallelAgents) — until the
	// new server's own first beat says how wide it really is.
	m.caps.follow(entry)
}

// fallover follows a Server fallback of the session seat (ADR 0105) that the engine has ALREADY
// committed mid-Turn: the seat's resolver landed on the fallback named, the engine rehomed onto it
// and bound its model, and this moves everything outside the engine onto the same server (arrive),
// from the very landing the engine was handed. The landing's beat is also recorded as the server's
// observation (liveSettings.observe), as a beat-driven rebind records it, so a later `/settings`
// edit re-states the fallback's window and dial rather than the primary's.
//
// It answers what the display adopts — the endpoint, the alias, the model and the window the engine
// was handed, and the window, dial, effort tell and advertised models the fallback's beat reported
// (the settle the display runs at the Turn boundary judges a live effort override against that tell,
// ADR 0060 D8; the models are the /model picker's offering on the fallback)
// — beside the entry it arrived on, so the arrival tail it is the step of (rootWiring.followFallback,
// arrive) reads the very landing this one did; and an error when the seat never landed on that name,
// which leaves everything where it was.
func (m sessionMover) fallover(name string) (tui.ServerFallbackResult, config.ServerEntry, error) {
	if m.fallback == nil {
		return tui.ServerFallbackResult{}, config.ServerEntry{},
			fmt.Errorf("server fallback onto %q: no fallback is wired", name)
	}
	landing, ok := m.fallback.landing(name)
	if !ok {
		return tui.ServerFallbackResult{}, config.ServerEntry{},
			fmt.Errorf("server fallback onto %q: the seat never landed there", name)
	}
	model, window := landing.answer.Rebind.Model, landing.answer.Rebind.MaxContextTokens
	m.arrive(landing.entry, landing.dial, model, window)
	dialect := landing.observed.EffortSupport.Dialect
	m.live.observe(landing.observed.ContextWindow, providerEffortDialect(dialect))
	return tui.ServerFallbackResult{
		Endpoint:        landing.entry.Endpoint,
		HostAlias:       landing.entry.Name,
		Model:           model,
		ContextWindow:   window,
		ObservedWindow:  landing.observed.ContextWindow,
		ObservedDialect: dialect,
		ObservedEffort:  landing.observed.EffortSupport,
		ObservedModels:  landing.observed.AvailableModels,
	}, landing.entry, nil
}

// upstreamChoices assembles the servers this session can be switched to: the `servers:` list
// verbatim, in file order, because since ADR 0036 that list is the single definition of what
// upstream servers exist. A session that started on a configured entry needs nothing added — the
// server it is on is already one of the rows, under the one name that labels it, selects it, and
// calls it in the footer.
//
// The one server the list cannot contain is the EPHEMERAL entry a raw `--endpoint`/`APOGEE_ENDPOINT`
// override builds for this run alone (ADR 0036 decision 6): it is unnamed, deliberately unwritten,
// and nowhere in the file. Only then is a row synthesized, prepended, carrying the resolved facts
// that run was built from — the endpoint's host as its label (config.aliasFromEndpoint, the same
// fallback the footer uses), the override key, and the override hint. That keeps ADR 0028's "the
// startup server is always offered" invariant true, so a user who overrides their way onto a rented
// box can still switch to a listed server and come back, without the override becoming config.
//
// Deriving the synthesized row from the ephemeral case alone is also what dissolves the edge the
// endpoint-equality test used to leave open: a configured startup can no longer be offered twice
// under two labels. That the synthesized LABEL does not collide with a configured `name` is not
// this function's doing but the alias's own: it is kept distinct where it is synthesized, by
// suffixing a host that equals a configured name `" (endpoint)"` (config.aliasFromEndpoint), so
// the row findServer resolves below is the row the user picked.
func upstreamChoices(opts config.Options) []config.ServerEntry {
	entries := make([]config.ServerEntry, 0, len(opts.Servers)+1)
	if opts.StartupEphemeral {
		entries = append(entries, config.ServerEntry{
			Name:     opts.HostAlias,
			Endpoint: opts.Endpoint,
			APIKey:   opts.APIKey,
			Model:    opts.Model,
			// The row IS the override entry, so it carries the mark a switch back to it states.
			Ephemeral: true,
		})
	}
	return append(entries, opts.Servers...)
}

// serverChoices projects the assembled entries onto the renderer's view of them: the name, the
// endpoint and the entry's free-text `description:`, which is display and identity and nothing else.
// The per-server api key and discovery hint deliberately stop here — they are what the SWITCH needs,
// and the switch is the binary's half of the seam, so the renderer never holds a credential it has
// no use for.
//
// It is the ONE projection both pickers take their rows from, and the description reaches both. Only
// `/sub-agents-server` renders it (subAgentsServerRows), which is a rendering decision and belongs
// where rows are composed: a second projector that dropped the field would put the same knowledge in
// two places and let them drift. The measured summary (ADR 0085) is filled onto this projection's
// output by rootWiring.withStats, the one call both hosts make, so it too reaches both pickers from
// one place; this function leaves it nil.
func serverChoices(entries []config.ServerEntry) []tui.ServerChoice {
	choices := make([]tui.ServerChoice, len(entries))
	for i, e := range entries {
		choices[i] = tui.ServerChoice{Name: e.Name, Endpoint: e.Endpoint, Description: e.Description}
	}
	return choices
}

// findServer resolves the name the host asked to switch to against the assembled entries. The TUI
// picks from the very list serverChoices projected, so an unknown name is a backstop rather than an
// expected path — but it is answered with the candidates all the same, because the one surface this
// error can reach is a transcript note the user reads.
func findServer(entries []config.ServerEntry, name string) (config.ServerEntry, error) {
	for _, e := range entries {
		if e.Name == name {
			return e, nil
		}
	}
	return config.ServerEntry{}, fmt.Errorf("unknown server %q — configured: %s", name, config.ServerNameList(entries))
}

// configuredServer reports whether name labels an entry of the `servers:` list — the question the
// recording seam asks before writing a `server:` line (ADR 0036 decision 2), and deliberately a
// different question from findServer's: that one resolves against the SWITCHABLE rows, which include
// the synthesized ephemeral startup, while only a row the file actually holds is a choice a next
// session could start on.
func configuredServer(entries []config.ServerEntry, name string) bool {
	for _, e := range entries {
		if e.Name == name {
			return true
		}
	}
	return false
}

// ----------------------------------------------------------------------------
// The Parallel agents cap (ADR 0039 decision 2)
// ----------------------------------------------------------------------------

// parallelAgentsSetter is the engine mutation a cap install performs, named as the ONE method it
// needs so the holder below is exercisable without constructing an Agent — the upstreamSwitcher
// posture. Satisfied by *lateEngine (and, through it, by *apogee.Agent).
type parallelAgentsSetter interface {
	SetParallelAgents(width int)
}

// parallelAgentsCap owns the Parallel agents cap for the server this session is bound to right now
// and is the only thing that pushes it at the engine. It exists because the cap is resolved from two
// facts that arrive at different times and from different places: the bound entry's
// `parallel-agents:` PIN, which comes with the entry the moment the session moves onto it, and the
// server's own `total_slots`, which only a landed beat can report. Holding them apart and resolving
// at the point of install is what lets either arrive first — a pinned entry is capped before the
// first beat, an unpinned one the moment discovery answers — without a second, subtly different
// resolution growing beside ResolveParallelAgents. The third fact, the entry's default width, comes
// with the entry too and is held beside the pin for the one reader that has no entry in hand
// (current, below).
//
// It remembers the bound entry's NAME for one job: a `servers:` list the human edits mid-session
// (ADR 0037) has to be able to move the cap of the server the session is ALREADY on, and a name is
// what identifies an entry across a re-read (ADR 0036 decision 1). The ephemeral `--endpoint` entry
// is in no list, so it matches nothing and simply keeps what it was bound with — which is the honest
// answer for a server the file does not describe.
//
// The mutex is the upstreamHolder's, for the upstreamHolder's reason: follow runs on the Update
// goroutine (a `/server` switch, a first bind) while observe runs on the beat goroutine, so the two
// fields are genuinely shared. The engine seam it pushes through is itself anytime-safe
// (Agent.SetParallelAgents), so nothing here has to wait for a quiescent boundary.
type parallelAgentsCap struct {
	mu sync.Mutex
	// name is the bound entry's `servers:` name — how a re-read list is matched back to the server
	// this session is on. Empty until something is bound.
	name string
	// pinned is that entry's `parallel-agents:` value; 0 means the entry pins nothing, so the cap is
	// discovered.
	pinned int
	// observed is the last `total_slots` a beat could name for the CURRENT server, and 0 until one
	// does. It is forgotten on every move, because a slot count is a fact about one server and
	// carrying the retired server's width onto the new one is exactly the bug that would be
	// invisible.
	observed int
	// floor is the width the bound entry falls to when neither the pin nor a beat can say
	// (config.DefaultParallelAgents: 4 for a keyed entry, 1 otherwise). It is set from the entry at
	// every follow and relist rather than re-derived on read, because current's caller holds no
	// entry — a Firing's binding clears the key fields (wire_settings.go firingBinding) — and 0
	// until something is bound, which ResolveParallelAgents reads as 1.
	floor int

	engine parallelAgentsSetter
}

// newParallelAgentsCap builds the holder over the engine seam a resolved cap is pushed through.
// Nothing is bound yet, so the cap it would resolve is 1 — the serial width a session with no server
// honestly runs at.
func newParallelAgentsCap(engine parallelAgentsSetter) *parallelAgentsCap {
	return &parallelAgentsCap{engine: engine}
}

// follow takes the cap onto entry: the entry's pin becomes the pin, the retired server's observed
// slot count is dropped, and the resolved cap is pushed at the engine and returned. It is called at
// every point a session ARRIVES on a server — the startup bind, a first pick, a `/server` switch —
// which is exactly where the bound server's window is re-stated too.
//
// The return value is what makes the bind path work without a second call: an Agent that does not
// exist yet cannot be pushed at, so the binder seeds its Config with this number and the push is the
// no-op an unbound engine answers with.
func (c *parallelAgentsCap) follow(entry config.ServerEntry) int {
	c.mu.Lock()
	c.name, c.pinned, c.observed = entry.Name, int(entry.ParallelAgents), 0
	c.floor = config.DefaultParallelAgents(entry)
	width := config.ResolveParallelAgents(c.pinned, c.observed, c.floor)
	c.mu.Unlock()
	c.engine.SetParallelAgents(width)
	return width
}

// observe records what a landed beat could say about the current server's slot count and re-installs
// the cap. A beat that could name none (0) is not evidence the server changed — only that this beat
// could not say — so it is dropped rather than written, exactly as liveSettings.observe treats an
// unnamed window.
//
// The install is unconditional rather than change-detecting: it is one mutex and one int on the
// beat cadence, and a cap that is re-stated to the value it already had is indistinguishable
// from one nobody touched.
func (c *parallelAgentsCap) observe(slots int) int {
	c.mu.Lock()
	if slots > 0 {
		c.observed = slots
	}
	width := config.ResolveParallelAgents(c.pinned, c.observed, c.floor)
	c.mu.Unlock()
	c.engine.SetParallelAgents(width)
	return width
}

// current reports the width the bound server resolves to right now, and installs nothing. It is the
// door for a caller that COMPOSES a Config of its own rather than mutating the running engine — a
// scheduled Firing is that caller (schedule.go), and ADR 0031 is why it needs one: a Firing builds a
// second, short-lived Agent out of this session's shape, so the width it fans out at has to be the
// width the session it runs beneath is fanning out at. Its own Config was copied before the startup
// bind and carries a zero, which no engine reads as a cap.
//
// It is deliberately the only reader that does not push. follow, observe and relist each mark a MOVE
// the running engine has to be told about; a Firing asking how wide the server is changes nothing
// about the server or the session on it, and re-stating the Agent's cap on a Schedule's cadence,
// from the scheduler's goroutine, would be a mutation nobody asked for.
func (c *parallelAgentsCap) current() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return config.ResolveParallelAgents(c.pinned, c.observed, c.floor)
}

// relist re-resolves the cap from a re-read `servers:` list (ADR 0037's live apply): the entry that
// still carries the bound server's name supplies the pin and the default width — a key source
// edited in or out moves the floor with it — and the observed slot count is KEPT — nothing about
// the server changed, only what the file says about it. A list that no longer names this session's
// server leaves the cap exactly where it was, which is the same posture the switch list takes
// toward an entry the human deleted while the session was on it.
func (c *parallelAgentsCap) relist(entries []config.ServerEntry) int {
	c.mu.Lock()
	for _, e := range entries {
		if e.Name != "" && e.Name == c.name {
			c.pinned = int(e.ParallelAgents)
			c.floor = config.DefaultParallelAgents(e)
			break
		}
	}
	width := config.ResolveParallelAgents(c.pinned, c.observed, c.floor)
	c.mu.Unlock()
	c.engine.SetParallelAgents(width)
	return width
}

// hintObserver remembers how discovery resolved the configured model id on the last beat, so the
// rebind that follows can say WHY the session is bound to a model the server never advertised. The
// grade itself is discovery's own observation (provider.HintResolution, carried on every Beat since
// a hint is trusted rather than substituted); this is the composition root holding the latest one
// between the goroutine that observes it and the seam that explains it.
//
// It is keyed on the model the grade was reached FOR, because a grade is a statement about one id
// against one advertised list. A human picking another model from `/model` rebinds before any beat
// has observed that id, and answering that rebind with the retired id's grade would explain a new
// binding with the old one's evidence; an unmatched read is simply no grade, and the next beat
// supplies one.
//
// Its zero value is the honest cold start — nothing observed, no grade for any model — so it is held
// by value and needs no constructor. The mutex is parallelAgentsCap's, for its reason: observe runs
// on the beat goroutine while gradeFor runs on the Update goroutine.
type hintObserver struct {
	mu    sync.Mutex
	model string
	grade provider.HintResolution
}

// observe records what a landed beat resolved. A beat that names no model — an unreachable server,
// or the zero Beat an unbound holder answers with — is dropped rather than written: it is not
// evidence the hint stopped resolving, only that this beat could not say, the same posture
// parallelAgentsCap.observe takes toward an unnamed slot count.
func (o *hintObserver) observe(model string, grade provider.HintResolution) {
	if model == "" {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.model, o.grade = model, grade
}

// gradeFor reports how discovery resolved model, and "" when the last beat resolved a different id
// or none at all — a grade nobody observed says nothing about this binding.
func (o *hintObserver) gradeFor(model string) provider.HintResolution {
	o.mu.Lock()
	defer o.mu.Unlock()
	if model == "" || model != o.model {
		return ""
	}
	return o.grade
}

// hintNotice is the one line a Driver prints when the model it just bound is not one the server
// advertises — a session at its rebind seam (wire_verbs.go), an unattended run through the notices
// its composition returns (wire_firing.go), so the sentence is one thing said in one voice on every
// Driver (ADR 0031). Discovery no longer substitutes the first advertised model for an unmatched hint — it
// runs the id as configured — so the human has to be told that, and told what it cost: an unknown
// context window leaves the Budget inactive and bounds each request by ADR 0018's conservative
// ceiling, exactly as an advertised model that reports no window does, and a genuinely wrong id now fails loud on the next completion instead of
// quietly serving someone else's model. An exact match and the no-hint fallback are silent, because
// nothing surprising happened.
//
// The two windows are the observation and what the rebind actually bound (a `context-window:` pin
// outranks the observation, ADR 0024), which is why the base entry is named only when ITS number is
// the one in force: a variant slug inherits its window from the base entry, but a pinned session
// runs on the pin, and a notice crediting the base for a number the user pinned would be a lie about
// where the window came from.
func hintNotice(model string, grade provider.HintResolution, window, bound int) string {
	if grade != provider.HintBaseSlug && grade != provider.HintTrusted {
		return ""
	}
	notice := "model '" + model + "' is not advertised by the server; using it as configured"
	switch base, _, _ := strings.Cut(model, ":"); {
	case grade == provider.HintBaseSlug && window > 0 && bound == window:
		return notice + " (context window from base '" + base + "': " + format.Tokens(window) + ")"
	case bound > 0:
		return notice + " (context window: " + format.Tokens(bound) + ")"
	default:
		return notice + " (context window unknown — requests bounded by a conservative assumption, Budget inactive)"
	}
}
