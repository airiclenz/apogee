package agent

// Rebinding the Agent's per-model bindings (ADR 0024). The Upstream's loaded model can change
// under a running session — the host's heartbeat observes it — and every per-model decision the
// engine made at construction (the wire model id, the system-prompt template, the context
// window) then describes a model that is no longer there. Rebind is
// the one entry point that swaps all of them together, and the deferred-binding relaxation
// (Config.Model may start empty, errNoModelBound guards Submit) is what lets a session start
// before any model is known at all.
//
// The Server fallback rehome lives here too (rehome, followUpstream): the one move that is not
// idle-only (adr-0028-amend-1102), applied by the loop itself at the request boundary.
//
// SwitchUpstream lives here too: moving the session to another SERVER is the same lifecycle
// concern one level up — it leaves the session unbound and lets the new Upstream's first
// observed model complete the move through Rebind, so there is still exactly one way to bind.

import (
	"context"
	"errors"
	"fmt"
	"time"

	apogeectx "github.com/airiclenz/apogee/internal/context"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/processing"
	"github.com/airiclenz/apogee/internal/prompt"
	"github.com/airiclenz/apogee/internal/provider"
)

var (
	// errRebindMissingModel refuses a spec that names no model. Rebind BINDS a model; unbinding
	// is not a thing the host asks for (an unreachable server is an observation the host reports,
	// not a reason to tear the engine's bindings down mid-session).
	errRebindMissingModel = errors.New("apogee: Rebind: spec.Model is required")

	// errNoModelBound refuses a Submit on an Agent that has no model bound yet — the cost of the
	// deferred binding New now allows. It is a request-time gate, not a construction one: a
	// model-less Agent is a legitimate, fully-usable object (the host can clear context, restore a
	// session, switch mode) right up to the point where a request would have to name a model.
	errNoModelBound = errors.New("apogee: no model is bound — Rebind to the model the Upstream serves before submitting")
)

// RebindSpec carries the per-model bindings the composition root re-resolved for an observed
// model change (ADR 0024). It is computed WHOLE by the caller: which system-prompt template a
// model gets (ADR 0023) is a config question resolved in cmd/apogee, so the engine neither reads
// config.yaml nor re-derives an identity — it applies what it is handed, atomically.
//
// It is deliberately NOT the whole Config: mode, approvals, confinement and the conversation are
// session state that a model switch has no business resetting. The tool ROSTER left that list with
// ADR 0057 — which tools a model is offered is a fact about the model (a small model drowns in a
// menu a big one wants), so it is a per-model binding like the rest and rides here, as the third
// axis of Profile below rather than as a field of its own.
//
// Two fields are the stated exceptions to "per-model", MaxOutputTokens (ADR 0046's amendment) and
// ResponseReserveFraction: the reply ceiling and the share of the window that reply is given both
// describe the SERVER, and they ride here because neither the `max-output-tokens:` nor the
// `response-reserve:` pin has an engine setter of its own — the atomic commit a rebind already makes
// is the only door a live edit of either can take. Both are optional precisely so those exceptions
// cost the other callers nothing: a spec that says nothing about a bound leaves it exactly as it was.
//
// The model profile used to be on that list. This doc said "`model-profile` is global, not
// per-model — see Config.Profile; SetProfile is its separate, explicit door", and ADR 0044
// reverses exactly that clause: a tool-call format and a thinking-tag shape are facts OF the model
// (its chat template), not a dialect the human chose, so the profile joins the per-model bindings
// and a switch applies it atomically with them. SetProfile stays as the same-model door a config
// edit takes; both run the one applyProfile.
type RebindSpec struct {
	// Model is the model id to send on the wire. Required — an empty spec is refused.
	Model string
	// SystemPrompt is the re-selected prompt TEMPLATE for the new model; "" ⇒ no system prompt.
	SystemPrompt string
	// MaxContextTokens is the BOUND context window in tokens — the caller has already applied a
	// configured `context-window:` pin over the observed one. 0 ⇒ unknown, which leaves the
	// Budget inactive and the structural bounds on ADR 0018's conservative ceiling, exactly as an
	// undiscovered window does.
	MaxContextTokens int
	// MaxOutputTokens is the ceiling on ONE reply from the server this session is on — the bound
	// `servers:` entry's `max-output-tokens:` pin, carried as written (ADR 0046). It is the one
	// field here that is not a per-MODEL fact: the ceiling describes the SLOT, and it rides this
	// spec because the pin has no engine setter of its own, so the only door a live edit of it can
	// reach the engine through is the re-resolution the caller is already driving.
	//
	// A POINTER, and that is the whole contract — it is serverBinding's presence rule
	// (serverbinding.go) surfacing on the public spec: nil ⇒ this spec says NOTHING about the reply
	// ceiling and whatever is in force stands, which is what keeps a caller that re-resolved only
	// the per-model bindings from silently un-bounding a reply an entry pinned — the failure a plain
	// int would make the DEFAULT. A non-nil value is applied as written, the ZERO included: 0 is the
	// operator dropping the pin, and the engine derives the cap from the reply room the Budget
	// reserves again (maxOutputTokens, loop.go), never "no cap at all".
	MaxOutputTokens *int
	// ResponseReserveFraction is the share of the bound context window held back for ONE reply on the
	// server this session is on — the bound `servers:` entry's `response-reserve:` resolved over the
	// top-level key by the caller (config.ResolveResponseReserve). Like the ceiling above it is a fact
	// about the SLOT rather than about the model, and it rides this spec for the ceiling's reason: the
	// share has no engine setter of its own, so the re-resolution the caller is already driving is the
	// only door a live edit of it can reach the engine through.
	//
	// A POINTER on the ceiling's contract, serverBinding's presence rule again: nil ⇒ this spec says
	// NOTHING about the split and whatever share is in force stands — which is what keeps a caller
	// that re-resolved only the per-model bindings from silently re-dividing a window an entry
	// pinned. A non-nil value is applied as written, the ZERO included: 0 is "neither scope states
	// a share", and internal/context.Allocate hands the split back to its own built-in default
	// rather than to the departed entry's number.
	ResponseReserveFraction *float64
	// Profile is the model profile re-resolved for the new model (ADR 0044): how it speaks the
	// wire, on the axes of tool-call format and inline thinking channel — and, since ADR 0057,
	// WHICH TOOLS it is offered, on the third axis Tools. It replaces the current profile
	// outright, and the ZERO value is meaningful — native tool calls, no inline thinking, no
	// roster deltas — so a model that matches no user entry and no shipped shape parses, and is
	// offered exactly the menu, an unprofiled session gets. A profile the processing seam cannot
	// translate fails the whole spec, leaving every binding standing.
	//
	// The roster axis is the RESOLVED delta pair for this model, computed whole by the caller like
	// everything else here (the axis-wise ladder profile > global > build default lives in the
	// composition root — ADR 0031). The engine applies it to the set it composed ITSELF; a host
	// that injected Config.Tools or took the SwapTools door owns its set and folds its own deltas
	// in where it builds (applyRoster).
	Profile domain.ModelProfile
	// EffortDialect is the wire shape the server this session is on reads a thinking-effort intent
	// in — `chat_template_kwargs`, OpenRouter's `reasoning` object, or OpenAI's top-level
	// `reasoning_effort` (ADR 0060). It is the THIRD field here that is not a per-MODEL fact, and
	// it rides this spec for the two bounds' reason: the dialect is detected per SERVER (or pinned
	// by that entry's `effort-dialect:`), and neither the detection nor the pin has an engine
	// setter of its own, so the atomic commit a rebind already makes is the only door either can
	// reach the engine through.
	//
	// A plain value rather than a pointer, and that is deliberate: the caller resolving a binding
	// always knows what the server said about the dial, so there is nothing to be silent about —
	// the binding states it ALWAYS present (serverbinding.go) — and the zero
	// (provider.EffortDialectNone) is itself the meaningful answer — "this server advertises no
	// dial", which keeps the historical `chat_template_kwargs` shape and so reproduces the request
	// bytes that predate the dialect seam (ADR 0031). It is the ONLY effort fact that crosses into
	// the engine: the level vocabulary a server reports, and the level it defaults to, stay
	// host-side.
	EffortDialect provider.EffortDialect
	// Price is the bound `servers:` entry's `price:` (ADR 0093 decision 3), the FOURTH field here
	// that is not a per-MODEL fact. It rides this spec for the two bounds' reason: a `price:` edited
	// on the entry the session is on is an ADR 0037 edit (Amendment 2026-08-24) with no engine
	// setter of its own, so the re-resolution the caller is already driving is the door it reaches
	// the engine through — and from that commit on, every recorded call is priced at the new rate,
	// none already recorded is repriced.
	//
	// A POINTER on the ceiling's contract: nil ⇒ this spec says NOTHING about the price and the one
	// in force stands; a non-nil value is applied as written, the unpriced zero included — an edit
	// that DROPS the entry's `price:` leaves later calls unpriced, never billed at the old rate.
	Price *domain.ServerPrice
}

// Rebind swaps the Agent's per-model bindings at a quiescent boundary — the wire model, the
// system-prompt template, the context window the Budget, Compaction and Pruning measure against,
// and the profile with the tool roster its third axis spells (ADR 0057)
// — and rebinds the provider client's wire model with them. It is the
// engine half of the heartbeat's observed model change (ADR 0024). A spec may carry four facts that
// are NOT per-model — the reply ceiling (ADR 0046), the share of the window reserved for that reply,
// the wire dialect the server reads a thinking-effort intent in (ADR 0060) and the server's price
// (ADR 0093) — for the reason their fields state: none of the four has a setter of its own, so a
// live edit of them reaches the engine through this same atomic commit.
//
// Idle-only, like ClearContext and RestoreSession: it refuses mid-Exchange (ErrInputPending), and
// the host applies a change observed mid-Exchange at the terminal boundary instead. That
// discipline IS the synchronization — the loop's cfg reads all run inside Step/Compact on the
// host's worker goroutine, and the boundary the host crosses to call this establishes
// happens-before in both directions — so the hot loop needs no lock (ADR 0011's idle-only
// engine-call class, extended). The class has one exception, the Server fallback rehome (rehome,
// adr-0028-amend-1102), which the loop applies to itself mid-Turn; a seat that fell over is followed
// here before the spec lands.
//
// Validate-then-commit: every binding the spec carries is validated BEFORE anything is mutated,
// so a spec the new model cannot satisfy leaves every existing binding, and the whole
// conversation, exactly as it was.
//
// What stands: the conversation and Turn counters, the autonomy mode, session approvals and the
// confinement flag — and the reply ceiling, its reserve share and the price too, unless
// the spec names them: those describe the SERVER, so a spec silent about one (a nil
// MaxOutputTokens, ResponseReserveFraction or Price) leaves it exactly where the bind or the move
// that set it put it. A tool set the HOST owns stands as well, injected or swapped in: the engine composes
// no roster under it (applyRoster).
// What MOVES with the model, since ADR 0044: the profile and its parse-seam collaborators — and,
// since ADR 0057, the tool ROSTER the profile's third axis spells. The
// caller resolves it for the new model and hands it in on the spec; the same unexported
// applyProfile SetProfile uses installs it, so the next response is read in the new model's
// dialect rather than the departed model's, and the next request offers the new model's menu
// rather than the departed model's.
// What MOVES with the SERVER, since ADR 0060: the effort wire dialect, applied as the spec states
// it — the zero included, since "this server advertises no dial" is an answer about the server the
// session is on rather than a licence to keep the departed one's shape.
// What resets: the token estimator (its chars→token calibration described the OLD model) and the
// compaction saturation latch (it was judged against the old window).
func (a *Agent) Rebind(spec RebindSpec) error {
	if a.turns.inExchange {
		return domain.ErrInputPending
	}
	if spec.Model == "" {
		return errRebindMissingModel
	}
	// A seat that fell over while this Agent last stepped is followed first, so the spec lands on
	// the fallback's binding and a later Step does not put the fallback's stale binding back over
	// it (followUpstream).
	a.followUpstream()
	if err := prompt.Validate(spec.SystemPrompt); err != nil {
		return err
	}

	// Project the spec onto a COPY of the config through the one server binding (serverbinding.go):
	// which cells a model change states, and which it leaves standing — the two optional bounds
	// when nil, the dial facts always — is the constructor's contract, and applyTo is pure, so
	// nothing below can mutate the live Agent until the commit and a spec that fails a gate leaves
	// the Agent on the model that just went away. The copy carries the profile too, which is what
	// keeps `a.cfg = next` from putting the departed model's profile straight back over the one
	// applyProfile writes; and it carries the newly bound server's effort dialect mirrored onto the
	// Config — the live answer is the a.effortDialect field written inside the commit below, the
	// Config only ever SEEDS it (agent.go), but leaving the seed on the departed server's shape
	// would leave a stale value behind for any future reader of the Config to pick up.
	next := spec.binding().applyTo(a.cfg)

	// The last step that can fail: translating the new model's profile into its parse-seam
	// collaborators — and, once that has committed, composing the new model's tool roster off the
	// same profile's third axis (applyRoster). applyProfile is itself validate-then-commit, so an
	// untranslatable profile leaves the parsers, cfg.Profile, the tool set and every binding above
	// exactly as they were. It runs BEFORE `a.cfg = next` and writes a.cfg.Profile itself, which is
	// what lets the roster it composes read the profile now bound rather than the departed one;
	// next carries the same profile, so the assignment below puts back what is already there.
	if err := a.applyProfile(spec.Profile); err != nil {
		return err
	}

	// Commit — from here on nothing can fail. The Config lands under bindMu all the same: the
	// tools' feed of the secret value set (liveSecretValues) reads it from whatever goroutine a tool
	// runs on, a background workflow's included, which this method's idle discipline does not order.
	a.bindMu.Lock()
	a.cfg = next
	a.bindMu.Unlock()
	// The provider client's configured model WINS over the request's (provider.Client.encode), so the
	// wire model moves only if the Responder is told. It is an optional interface rather than a
	// widening of the Responder seam: a fake responder in a test simply does not implement it, and
	// a Responder with no notion of a model id has nothing to rebind.
	if binder, ok := a.seating.upstream.responder().(interface{ SetModel(string) }); ok {
		binder.SetModel(spec.Model)
	}
	// The dialect the next request expresses its effort in, taken as the spec states it — the zero
	// included, which is this server advertising no dial and keeps the historical
	// `chat_template_kwargs` shape, reproducing the request bytes that predate the dialect seam.
	// Written here, inside the commit, so a spec that failed a gate above moves it no more than it
	// moves the bindings beside it; it needs no lock, since the idle discipline orders it against
	// every reader (see this method's doc) — the Config alone has a reader that discipline does not
	// order, the secret feed above.
	a.effortDialect = spec.EffortDialect
	a.recalibrate()
	return nil
}

// recalibrate is the ONE reset a move makes, whether of the model (Rebind) or of the server
// (SwitchUpstream): the token estimator goes, since its chars→token calibration described the
// model just departed, and both fold latches go with it, since what they judged — that a fold
// faulted, or that it could not bring the history under the window's allocation — they judged
// against the server and model just departed (turnLifecycle.resetFoldLatches). It runs inside
// the commit, after nothing can fail, so a spec a gate refused moves neither.
func (a *Agent) recalibrate() {
	a.tokens = apogeectx.NewTokenEstimator()
	a.turns.resetFoldLatches()
}

// UpstreamSpec carries the new Upstream target Agent.SwitchUpstream moves the session to: where the
// server lives, how to authenticate to it, and what it BOUNDS a session to in tokens. That last pair
// belongs here for the reason the first two do — a context window, a reply ceiling and the share of
// the window that reply gets are facts about the SLOT, so a session moved to another server measures
// against THAT server's numbers
// rather than against the retired one's (ADR 0045's per-entry `context-window:`, ADR 0046's
// `max-output-tokens:`). Both are computed WHOLE by the caller, the posture RebindSpec takes for the
// per-model bindings: the engine applies what it is handed and reads no config of its own (ADR 0031).
//
// It still names no model — a switch UNBINDS the model rather than guessing what the new server
// serves (ADR 0024's one-code-path rule: the new Upstream's first observed model binds through
// Rebind like every other binding does).
//
// Every field here but one is a plain value, and every one of those is applied as written, the zero
// included: a switch states ALL of them present on the one server binding (serverbinding.go —
// absent keeps, present replaces), because an absent pin is a fact about the new server rather than
// a licence to keep the retired one's number. The per-field docs below say what each zero means; the
// rule that makes the zero land is the binding's. The exception is StreamIdleTimeout, a pointer
// whose nil keeps the session's window and whose stated value — 0 included — replaces it.
type UpstreamSpec struct {
	// Endpoint is the new Upstream's base URL. Required — errMissingEndpoint stands.
	Endpoint string
	// APIKey is the new server's bearer token; "" sends no auth header. Keys are per-server, so
	// this replaces the old one outright rather than being carried over.
	APIKey string
	// Wire is the protocol family the new server speaks — the entry's `wire:` key, "openai" or
	// "anthropic" (ADR 0078; domain.Config.Wire's spelling, converted at the dial). It rides the
	// switch for the key's reason: a wire is a fact about the server being dialled, so the
	// replacement client speaks the arrived-at server's protocol and never the retired one's. ""
	// folds to openai, which is what every entry that names no wire has always been served.
	Wire string
	// ServerName and ServerDescription are the new Upstream in the HUMAN's words — the `servers:`
	// entry being switched to and its free-text `description:` (ADR 0069, domain.Config's pair of
	// the same name). They ride the switch rather than being pushed separately because they
	// describe the very server the endpoint above dials: a session moved to another box must not
	// keep telling the model it is on the retired one, and two doors for one move is exactly the
	// gap a stale name falls through. Both may be empty — a host that names no servers says
	// nothing about the seat, which is what every session did before this existed.
	ServerName        string
	ServerDescription string
	// RequestExtra is the new server's `request-extra:` passthrough (ADR 0085) — the entry's
	// canonical JSON object, merged over every request body the replacement Client encodes. It
	// rides the switch for the wire's reason: it is a fact about the server being dialled. "" ⇒
	// the entry names none — applied, not skipped, so the retired server's keys never reach this one.
	RequestExtra string
	// APIPrefix is the new server's `api-prefix:` (domain.Config.APIPrefix): the path its standard
	// API hangs off. It rides the switch for the wire's reason, a path being a fact about the server
	// being dialled. "" ⇒ `/v1` and `/` ⇒ no prefix, both applied as written, so a move off a
	// prefix-less server back to a default one dials `/v1` again.
	APIPrefix string
	// StreamIdleTimeout is the new server's stream-idle window — how long a stream from it may stay
	// silent before the replacement Client cuts it (domain.Config.StreamIdleTimeout): the entry's
	// own `stream-idle-timeout:`, else the root key, as the caller resolved it. It rides the switch
	// for the wire's reason, a slow server's silence being a fact about that server, and it bounds
	// the replacement dial and every delegate fold read off the Config after it. It is the one
	// POINTER here: nil ⇒ the caller states no window and the session's stands; a stated value
	// replaces it as written, 0 included, which turns the cut off on the new server.
	StreamIdleTimeout *time.Duration
	// Price is the new server's `price:` (ADR 0093 decision 3). It rides the switch for the
	// passthrough's reason: what a call costs is a fact about the server it goes to, so every call
	// recorded after the switch is priced at the arrived-at entry's rate and none before it is
	// repriced. The zero ⇒ the entry states no price — applied, not skipped, so a move off a priced
	// server counts the new one's calls as unpriced rather than billing them at the retired rate.
	Price domain.ServerPrice
	// Vision is the new server's `vision:` opt-in to image input (domain.Config.Vision). It rides
	// the switch for the price's reason — whether a server reads images is a fact about the server —
	// and false is applied, not skipped, so a move off a vision server never sends the new one an
	// image: history's images go out as their omission text and a new one is refused.
	Vision bool
	// ServerEphemeral says the new server is the one-run `--endpoint` entry rather than a `servers:`
	// entry (domain.Config.ServerEphemeral). It rides the switch for Vision's reason, and false is
	// applied, not skipped, so a move to a configured entry stops calling the server ephemeral.
	ServerEphemeral bool
	// MaxContextTokens is the BOUND context window in tokens on the new server — the caller has
	// already applied the new entry's `context-window:` pin over whatever the session ran on, exactly
	// as RebindSpec.MaxContextTokens carries the resolved window for a model change. 0 ⇒ nobody named
	// one, which leaves the Budget inactive (and the bounds on the conservative ceiling) until the new
	// server's first observed window binds through Rebind — the state a session before its first beat is already in,
	// and the honest one here, since no request can open while nothing is bound. Keeping the RETIRED
	// server's window instead would budget against a number describing a machine this session no
	// longer talks to.
	MaxContextTokens int
	// WorkingWindow is the room INSIDE that window the session works in on the new server — the new
	// entry's `working-window:` resolved over the top-level key by the caller
	// (config.ResolveWorkingWindow), like the window beside it and for its reason: how much room is
	// affordable is a statement about the slot. 0 ⇒ neither scope bounds anything, which leaves the
	// advertised window as the whole working room — applied, not skipped (the binding rule above):
	// keeping the RETIRED server's bound would work in a room describing a machine this session no
	// longer talks to.
	WorkingWindow int
	// MaxOutputTokens is the ceiling on ONE reply from the new server — the new entry's
	// `max-output-tokens:` pin, carried as written (ADR 0046). 0 ⇒ that entry pins no cap, and the
	// engine derives one from the reply room the Budget reserves out of the window above — applied,
	// not skipped (the binding rule above), as the DelegationTarget's is (delegationtarget.go): a cap
	// of nothing is not a broken session, it is a session deriving its own, while keeping the old
	// pin would bound a reply from this server at a number describing another one.
	MaxOutputTokens int
	// ResponseReserveFraction is the share of the window above held back for one reply on the new
	// server — the new entry's `response-reserve:` resolved over the top-level key by the caller
	// (config.ResolveResponseReserve), like the window beside it and for its reason: how a window is
	// split is a statement about the slot the reply has to fit in. 0 ⇒ neither scope states a share,
	// which hands the split back to the engine's own built-in one (internal/context.Allocate) —
	// applied, not skipped (the binding rule above), since keeping the RETIRED server's share would
	// divide this server's window by a number describing another one.
	ResponseReserveFraction float64
}

// SwitchUpstream moves the session to another Upstream: it binds a fresh provider client at
// spec.Endpoint carrying spec.APIKey, and leaves the session with NO model bound. It is the
// engine half of the host's `/server` switch (ADR 0024).
//
// A new client rather than a mutated one is the provider's own contract (provider.Client.SetModel
// rebinds the model and deliberately never the endpoint), so the wire target moves atomically
// with the key rather than through two independent mutations.
//
// Unbinding is the honest posture, not a shortcut: the new server's model, context window,
// system-prompt template and model profile are all facts only that server can report, so the
// host's heartbeat discovers them and the ordinary Rebind applies them — one code path with the
// cold start and the late seed. errNoModelBound guards Submit in the gap, exactly as it does
// before a session's first bind.
//
// Idle-only, like Rebind: it refuses mid-Exchange (ErrInputPending) so no request is ever
// re-pointed at a different server underneath itself, and the boundary the host crosses to call
// this IS the synchronization for the loop's un-mutexed cfg reads.
//
// What stands: the conversation and Turn counters, the autonomy mode, session approvals, the
// confinement flag, and the resolved tools — none of them describe a server. The model profile
// also stands, still describing the model that just went away, until the follow-up Rebind
// re-resolves it for the new one; it is unreachable meanwhile, since no request can open while
// nothing is bound.
// What MOVES with the server: the token bounds the new entry states — the context window the Budget
// and Compaction measure against, the room inside it the session works in, and the ceiling the loop
// states on the wire for one reply — and the share of that window the new server holds back for the
// reply. All four are applied as the spec states them, the zeroes included, because an absent pin is a fact about the new server rather
// than a licence to keep the old server's number (see the spec's fields). The new entry's price
// moves on the same terms (ADR 0093): the calls recorded from here on are priced at it, an
// unpriced entry's counted as unpriced.
// What resets, with Rebind's own rationale: the token estimator (its chars→token calibration
// described a model this session no longer speaks to) and the compaction saturation latch (it was
// judged against a window that is no longer bound).
// What is TORN DOWN: the client being replaced, when this session owns it (ratified call 9) — the
// switch is the point where it becomes unreachable, and nothing else would ever close it. The new
// client is owned in its turn, so a later switch, or Close, retires it the same way.
func (a *Agent) SwitchUpstream(spec UpstreamSpec) error {
	if a.turns.inExchange {
		return domain.ErrInputPending
	}
	if spec.Endpoint == "" {
		return errMissingEndpoint
	}

	// Commit — from here on nothing can fail (a Dialer never does — provider.NewClient, the
	// default, reports a malformed endpoint at request time, matching construction).
	// The Inspector's capture is re-armed onto the new client, since an observer belongs to the
	// client it was built with: without this a `/server` switch would silently disarm a session
	// that started with `ui.inspector` on. The tap binds to THIS Agent, which is the one that will
	// speak over the new connection.
	// The Config as it will stand on the new server, projected through the one server binding
	// (serverbinding.go): the dial facts, the seat's human words and all four token bounds move as
	// the spec states them, the zeroes included, and the model unbinds — which cells a switch states
	// is the constructor's contract. It is composed BEFORE the dial because the replacement is
	// dialled under the NEW server's wire (ADR 0078): dialOptions composes from the Config of the
	// Agent that speaks over the connection, and that Agent is about to be on spec's server.
	arrived := spec.binding().applyTo(a.cfg)
	opts, tap := dialOptions(arrived)
	tap.bind(a)
	// The retired client goes down with the server it dialled: a switch is the one moment where a
	// client this session OWNS stops being reachable, so skipping the teardown would strand its
	// idle sockets to the old server for the rest of the session. A client shared from a parent is
	// left running — it is not this Agent's to close. The error is dropped deliberately rather than
	// swallowed: the switch has already committed above, and provider teardown reports nothing a
	// caller could act on (Client.Close always succeeds), so surfacing it would say the move failed.
	_ = a.closeOwnedUpstream(a.seating.upstream.responder())
	// The holder left behind is retired first: a background workflow child still reading it falls
	// over no more, so a fault there abandons rather than moving the seat after the human did.
	a.seating.upstream.retire()
	// A FRESH holder, never a replace of the one this Agent holds: that holder may be shared — with a
	// background workflow's host that copied it (backgroundHost), which stays on the client it
	// started with — so the switch moves this Agent alone, as it always has. It stays on the seat
	// the old one named, and at generation zero it carries no rehome binding, so the generation this
	// Agent has applied starts over with it (followUpstream). The seat's resolver is kept (switched):
	// a switch moves the seat to another server and never disarms its fallover. A seat that had
	// fallen over is moved back by exactly this door (adr-0028-amend-1102).
	a.seating = a.seating.switched(newSharedUpstreamOn(a.seating.upstream.seatOf(), a.dial(spec.Endpoint, "", spec.APIKey, opts...)))
	// The projected Config lands whole — the human's words for the box just dialled move WITH it
	// (ADR 0069: the orientation block's Delegations line describes the session seat from these,
	// and an empty spec field clears rather than keeps, since the retired server's name describes
	// a machine this session no longer talks to, exactly like the window and the reply cap). Under
	// bindMu, for the reader Rebind's commit names (liveSecretValues).
	a.bindMu.Lock()
	a.cfg = arrived
	a.bindMu.Unlock()
	a.recalibrate()
	return nil
}

// rehome is the Server fallback move (ADR 0105): the fallback a FallbackSwitch answer names becomes
// the Upstream of this Agent's seat, mid-Turn. It is the ONE exception to the idle-only class that
// Rebind and SwitchUpstream belong to (adr-0028-amend-1102, amending ADR 0028 decision 3; ADR 0011):
// the request it moves has already failed and its partial reply is discarded, and the loop applies
// the move itself at the request boundary (respondAndReview → step), so nothing in flight is
// re-pointed underneath itself and the loop's un-mutexed cfg reads stay on the goroutine that
// writes them.
//
// It shares SwitchUpstream's shape — a fresh client dialled from the arrived-at Config's dial
// options, the Inspector's capture re-armed onto it, the retired client torn down when this Agent
// owns it — and binds the model in the same step through the answer's RebindSpec, which the Driver
// resolved from one beat on the fallback. Everything is validated before anything moves: an answer
// with no endpoint, no model, an invalid prompt template or a profile the parse seam cannot
// translate is refused (false) and the Turn is abandoned as with no resolver.
//
// The move goes into the seat's sharedUpstream, so every Agent on the seat follows it: the
// holder is replaced only while it is still at the generation the faulted request went out at, so
// the first Agent to arrive moves the seat and announces it with one UpstreamSwitchedEvent, and an
// Agent arriving after it dials nothing and simply follows (true). A holder a server switch retired
// while the resolver waited moves nothing and is refused (false), so a background workflow child
// abandons rather than moving the seat after the human did. A routed child's holder is its own, so on the
// Sub-agents seat the announcement is the first sibling's to claim the move in the tree-shared
// delegation latch instead (announcesRehome); the tree's re-latch onto the fallback is not the
// rehome's but the consult's, which observes the landing whether or not a holder moves
// (consultResolver). A session-seat move's answered width is stated on the root by the Agent that
// moved the seat (stateSessionWidth). The binding itself is applied by followUpstream, on this
// Agent's own goroutine, when the loop re-arms the request.
func (a *Agent) rehome(turn int, reply completion, answer FallbackAnswer) bool {
	spec, bind := answer.Upstream, answer.Rebind
	if spec.Endpoint == "" || bind.Model == "" {
		return false
	}
	if err := prompt.Validate(bind.SystemPrompt); err != nil {
		return false
	}
	if _, _, err := processing.ParserFor(bind.Profile); err != nil {
		return false
	}
	b := &rehomeBinding{upstream: spec, rebind: bind}
	// Dialled under the ARRIVED-AT Config, as SwitchUpstream dials: the wire, the idle window and the
	// passthrough are the fallback's.
	opts, tap := dialOptions(b.applyTo(a.cfg))
	retired, outcome := a.seating.upstream.rehome(reply.generation, b, func() provider.Responder {
		return a.dial(spec.Endpoint, bind.Model, spec.APIKey, opts...)
	})
	switch outcome {
	case rehomeRefusedRetired:
		return false // a server switch retired the holder mid-resolve; the Turn abandons (ADR 0089)
	case rehomeFollows:
		return true // another Agent on the seat moved it first; this one follows that move
	}
	tap.bind(a)
	// Torn down for SwitchUpstream's reason when this Agent owns it. A request a sibling still
	// streams over it keeps its connection: the teardown closes only idle sockets.
	_ = a.closeOwnedUpstream(retired)
	a.stateSessionWidth(answer)
	if !a.announcesRehome(answer) {
		return true
	}
	a.cfg.Events.Emit(domain.UpstreamSwitchedEvent{
		EventBase:  a.base(turn),
		FromServer: a.cfg.ServerName,
		FromModel:  reply.requested,
		ToServer:   answer.Server,
		ToModel:    bind.Model,
		Fault:      faultLabel(reply.fault),
		Waited:     answer.Waited,
		Seat:       a.seating.upstream.seatOf(),
	})
	return true
}

// announcesRehome reports whether this Agent's landed rehome is the one that announces the seat's
// move. On the session's seat every Agent shares one sharedUpstream, so the replace lands once per
// failed generation and the Agent it landed for announces it. A routed child on the Sub-agents seat
// speaks over a holder of its own, so every routed sibling's replace lands; there the seat's one
// announcement is the first sibling's to claim the move — keyed by the seat's resolver and the
// server it moved to (claimFallbackKey) — in the delegation latch the whole tree shares, claimed
// only here, after its replace moved, so a caller cancelled before it moved anything never spends
// the claim; every other sibling moves its own holder silently. The engine owns the claim, so a
// routed fallover is announced exactly once whatever resolver the Driver handed it (ADR 0031).
func (a *Agent) announcesRehome(answer FallbackAnswer) bool {
	if a.seating.upstream.seatOf() == domain.UpstreamSeatSession {
		return true
	}
	return a.delegation.claimAnnouncement(claimFallbackKey(a.seating.fallback, a.seating.upstream, answer.Server))
}

// stateSessionWidth applies a landed session-seat rehome's answered width to the root, as
// SetParallelAgents does, through the root's setter the tree's latch carries (setSessionWidth), so
// the move lands on the root's stated width and fan-out ceiling whichever Agent of the tree — the
// root, an unrouted child, a session-seated one — landed it. Only the Agent whose replace moved the
// seat calls it, so one move states the width once. An answer of 0 (FallbackAnswer.ParallelAgents)
// and a Sub-agents seat rehome leave the width alone: a routed move states its width as the far
// width, through the re-latch (relatchDelegation).
func (a *Agent) stateSessionWidth(answer FallbackAnswer) {
	if answer.ParallelAgents <= 0 || a.seating.upstream.seatOf() != domain.UpstreamSeatSession {
		return
	}
	if set := a.delegation.setSessionWidth; set != nil {
		set(answer.ParallelAgents)
	}
}

// consultResolver asks the seat's resolver about report — the respond phase's one consult
// (consultFallback) — and, on the Sub-agents seat, observes where the resolver's run lands, so the
// tree re-latches onto a fallen-over Sub-agent server when the landing commits rather than only
// when a routed child applies it. A switch answer re-latches at once (relatchDelegation), whether
// or not ctx was cancelled as it came back. A wait cancelled before the run answered — the user's
// Esc, a cancelled Firing caller — leaves the run going, since a resolver runs it detached from every
// caller (FallbackResolver), so the engine joins it on a context free of that cancel when the
// resolver is a FallbackLandingJoiner (awaitLanding): a routed spawn made after every caller was
// cancelled still dials the fallback before any beat re-states it, on every Driver (ADR 0031).
func (a *Agent) consultResolver(ctx context.Context, report FallbackReport) FallbackAnswer {
	resolver := a.seating.fallback
	answer := resolver.Resolve(ctx, report)
	if a.seating.upstream.seatOf() != domain.UpstreamSeatSubAgents {
		return answer
	}
	switch {
	case answer.Verdict == FallbackSwitch:
		a.relatchDelegation(resolver, answer)
	case ctx.Err() != nil:
		a.awaitLanding(ctx, resolver, report)
	}
	return answer
}

// awaitLanding observes, off the caller's goroutine, where resolver's run for report lands after the
// caller's own wait was cancelled: it joins the run still going through the resolver's
// FallbackLandingJoiner on ctx stripped of its cancel, and re-latches from a switch. It never calls
// Resolve, which with the run ended and dropped in between would start a grace window and a walk no
// caller waits for; a run no longer in flight answers nothing. It does nothing when the resolver has
// no joiner, or unless the latch is still armed on resolver: a seat the human or a relist has moved
// since has no landing to wait for. The observer ends when the run does, under the backstop a
// resolver's detached run carries.
func (a *Agent) awaitLanding(ctx context.Context, resolver FallbackResolver, report FallbackReport) {
	joiner, isJoiner := resolver.(FallbackLandingJoiner)
	if !isJoiner || !a.delegation.isArmedOn(resolver) {
		return
	}
	detached := context.WithoutCancel(ctx)
	go func() {
		answer, joined := joiner.JoinLanding(detached, report)
		if joined && answer.Verdict == FallbackSwitch {
			a.relatchDelegation(resolver, answer)
		}
	}()
}

// relatchDelegation re-latches the tree's Delegation target onto the fallback a routed landing names
// (FallbackAnswer.Target), and states its width on the root, so the spawns after the move route to
// the fallback rather than to the dead Sub-agent server. Only the first observation of each landing
// per (resolver, server) in the tree is offered to the latch, so a straggler, or a later consult of
// a resolver run that cached its switch, moves no latch: the move was latched once, and a target a
// beat or the human has put there since stands. With no Target it does nothing; and it re-latches
// only while resolver — the landing child's seat resolver — is still the one the latch is armed on
// (delegationLatch.relatch), so a `/sub-agents-server` switch or a relist made while the resolver
// waited wins. The engine owns the re-latch, so it lands the same on every Driver (ADR 0031).
func (a *Agent) relatchDelegation(resolver FallbackResolver, answer FallbackAnswer) {
	if answer.Target == nil {
		return
	}
	a.delegation.relatch(resolver, answer.Server, answer.Target)
}

// followUpstream re-applies the seat's rehome binding to this Agent's Config when the sharedUpstream
// has moved past the generation this Agent last applied (appliedGen), and reports whether it applied
// one. It runs on the Agent's own goroutine — at the top of every Step, before Pruning and
// Compaction judge the history against the window, and when the respond phase re-arms a request
// after a rehome — so the parent and every sibling on the seat speak to the fallback with the
// fallback's window, model, profile, parsers and effort dialect, never the primary's. A move with no
// binding (a bare replace) only advances appliedGen. appliedGen is written under bindMu, in the
// same critical section as the binding it names, so a background launch's copy (boundSnapshot)
// never pairs one generation with another's Config.
func (a *Agent) followUpstream() bool {
	gen, b := a.seating.upstream.binding()
	if gen == a.seating.appliedGen {
		return false
	}
	if b == nil {
		a.bindMu.Lock()
		a.seating.appliedGen = gen
		a.bindMu.Unlock()
		return false
	}
	a.applyRehome(gen, b)
	return true
}

// applyRehome commits a rehome binding, the holder's generation gen, to this Agent: the Config as
// the fallback states it, the profile's parse-seam collaborators and tool roster — re-composed when
// the engine owns the set, or rebuilt by the host's builder when the host injected it with one
// (hostRoster) — the server's effort dialect and gen as the applied generation, then the
// recalibration every move makes. The commit is taken under bindMu, the lock the exported accessors
// a Driver calls mid-Turn and a background launch's copy (boundSnapshot) read under. The profile
// was validated by the Agent that moved the seat (rehome), so the translation cannot fail here;
// were it to, every binding stands and only the generation advances.
func (a *Agent) applyRehome(gen uint64, b *rehomeBinding) {
	next := b.applyTo(a.cfg)
	textParser, stripper, err := processing.ParserFor(b.rebind.Profile)
	if err != nil {
		a.bindMu.Lock()
		a.seating.appliedGen = gen
		a.bindMu.Unlock()
		return
	}
	hostSet := a.hostRoster(next)
	a.bindMu.Lock()
	a.seating.appliedGen = gen
	a.cfg = next
	a.textParser = textParser
	a.stripper = stripper
	a.applyRoster()
	if hostSet != nil {
		a.tools = hostSet
	}
	a.effortDialect = b.rebind.EffortDialect
	a.bindMu.Unlock()
	a.recalibrate()
}

// boundState is a copy of the Agent cells a Server fallback rehome rewrites mid-Turn on the worker
// goroutine (applyRehome): the Config, the tool set, the profile's parse seam, the effort dialect
// and the seat with the generation its Config reflects. A background launch may run on a Driver's
// goroutine beside a Turn, so it reads these through one copy (boundSnapshot) and never off the
// live Agent.
type boundState struct {
	cfg           domain.Config
	tools         *domain.ToolRegistry
	textParser    processing.ToolCallParser
	stripper      processing.ContentStripper
	effortDialect provider.EffortDialect
	seating       seatBinding
}

// boundSnapshot copies the rehome's cells in one short critical section under bindMu's read lock,
// so the copy is one binding — never a Config of one generation beside the parsers or the applied
// generation of another. It calls nothing while it holds the lock, so no nested read can wait
// behind a rehome queued for the write lock.
func (a *Agent) boundSnapshot() boundState {
	a.bindMu.RLock()
	defer a.bindMu.RUnlock()
	return boundState{
		cfg:           a.cfg,
		tools:         a.tools,
		textParser:    a.textParser,
		stripper:      a.stripper,
		effortDialect: a.effortDialect,
		seating:       a.seating,
	}
}

// faultLabel is the short label an UpstreamSwitchedEvent names its triggering fault by: the class,
// with the HTTP status of a status fault ("status 503") and the code or slug of an in-band one
// ("in-band 529", "in-band overloaded_error").
func faultLabel(f provider.UpstreamFault) string {
	switch {
	case f.Class == provider.FaultStatus:
		return fmt.Sprintf("status %d", f.Code)
	case f.Class == provider.FaultInBand && f.Code != 0:
		return fmt.Sprintf("in-band %d", f.Code)
	case f.Class == provider.FaultInBand && f.ErrorType != "":
		return "in-band " + f.ErrorType
	default:
		return string(f.Class)
	}
}
