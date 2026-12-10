package main

// The Sub-agent server seam of the composition root (ADR 0045).
//
// The root `sub-agents-server:` key names one `servers:` entry, and every delegation this session
// makes then runs on THAT server — a smart model orchestrating while a cheaper one, possibly on
// another box, does the grunt work. What that server is serving, in which window and across how many
// slots, is not something a config file can know, so it is DISCOVERED: a second heartbeat Monitor
// observes the named entry on the session monitor's own cadence, and each beat is resolved into the
// one value the engine latches — the Delegation target.
//
// The split is ADR 0031's: the resolution happens HERE, at the layer that knows the file, the pins
// and the profile tiers, and the engine is handed a finished spec it applies
// without reading a line of config. And it is ADR 0042's degrade: a server that cannot be reached,
// or that binds no model, resolves to nil — which the engine reads as "not routing", so delegations
// run on the session's own Upstream exactly as they did before any of this existed.
//
// Two things make that degrade VISIBLE and keep it current. The routing STATE — are delegations
// going to the named server or to this session's own — is tracked beside the beat, and each time it
// changes the transcript says so once (ADR 0045 §4: per state change, never per spawn). And the
// named entry is re-read whenever `servers:` is edited mid-session (ADR 0037/0041), so naming a
// server starts observing, clearing the key stops and unlatches, and re-pointing it moves the whole
// thing to the other server — none of which waits for a relaunch.
//
// A key naming an entry the list does not carry is not a refusal: nothing is observed, delegations
// stay on the session's own upstream, and ONE notice says which name went missing and which names
// the file does carry (missingNameNotice).

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/airiclenz/apogee"
	"github.com/airiclenz/apogee/internal/config"
	"github.com/airiclenz/apogee/internal/heartbeat"
	"github.com/airiclenz/apogee/internal/profiles"
	"github.com/airiclenz/apogee/internal/provider"
	"github.com/airiclenz/apogee/internal/tui"
)

// delegationHost is the renderer's view of that seam ([tui.DelegationHost]): the three acts
// `/sub-agents-server` needs — what may be delegated to, the retarget itself, and the recording of
// the choice — as one value over the wiring root.
//
// It holds the root rather than the wiring alone, for serverHost's reason: only one of the three
// acts is the routing wiring's. The offered list is the LIVE `servers:` holder's (ADR 0037), and the
// recording is a splice into config.yaml — a path and a writer the wiring has never held and has no
// business holding.
type delegationHost struct{ w *rootWiring }

// Targets is the entries the file itself carries, projected onto the renderer's view of a server. It
// asks the HOLDER on every call rather than a launch snapshot, so an entry added mid-session is a
// delegation target the moment the edit lands — serverHost.List's contract, minus the one row that
// list adds: the synthesized ephemeral `--endpoint` startup (upstreamChoices) names no entry, so it
// could be neither resolved nor recorded here. Each target carries the entry's measured summary
// while `server-stats:` is on, as serverHost.List's rows do (rootWiring.withStats).
func (h delegationHost) Targets() []tui.ServerChoice {
	return h.w.withStats(h.w.live.serverList())
}

// Retarget points every delegation spawned from now on at the named entry, through the wiring that
// owns the latch, the second heartbeat and the posture keys (delegationWiring.Retarget). It refuses
// a name the live list does not carry, and changes nothing when it does.
//
// A pick that LANDED is mirrored onto the live settings projection, beside the `servers:` list and
// the `sub-agents-choice:` gate that projection already carries. A Firing raised from this session
// composes its own routing off that projection (firingConfig), so without the mirror a retarget
// would move the session's delegations and leave every later `/schedule` Firing routing to the
// entry the process launched with — which is exactly what firingInputs' own `opts` contract rules
// out (wire_firing.go).
func (h delegationHost) Retarget(name string) error {
	if err := h.w.delegation.Retarget(name); err != nil {
		return err
	}
	if h.w.live != nil {
		h.w.live.setSubAgentsServer(h.w.delegation.targetName())
	}
	return nil
}

// RecordChoice persists that choice as the `sub-agents-server:` key, and answers whether it wrote: a
// name in no `servers:` entry is skipped silently, which only this layer can tell, and the empty
// name — the picker's `auto` row — clears the key instead of writing one and reports written
// (recordSubAgentsServerChoice).
func (h delegationHost) RecordChoice(name string) (bool, error) {
	return h.w.recordSubAgentsServerChoice(name)
}

// delegationSetter is the engine mutation a resolved target is pushed through, named as the two
// methods it needs so the wiring below is exercisable without constructing an Agent — the
// upstreamSwitcher / parallelAgentsSetter posture. Satisfied by *lateEngine, and through it by
// *apogee.Agent.
//
// The two are deliberately one interface and deliberately different pushes. SetDelegationTarget is
// the DIAL fact, re-stated by every beat and cleared the moment the far server stops answering;
// SetDelegationSeat is the DISPLAY fact the orientation block renders, moved only where the human
// moves the key, so the standing system message stays a per-session constant (ADR 0069, ADR 0023
// §6). They travel together because one thing decides both — which `servers:` entry this session
// delegates to — and splitting the seam would let a retarget move one without the other.
type delegationSetter interface {
	SetDelegationTarget(*apogee.DelegationTarget)
	SetDelegationSeat(*apogee.DelegationSeat)
}

// subAgentServer is the named `servers:` entry as the wiring holds it: the entry itself — the dial
// facts a target is built from, the pins that outrank discovery, and the posture keys that apply
// while it is the target — beside the two things a beat on it needs, both derived from that entry
// and therefore replaced WITH it whenever the key is re-pointed somewhere else.
type subAgentServer struct {
	entry config.ServerEntry
	// beat observes the Sub-agent server with the key that server's entry resolved to. It is a func
	// rather than the *heartbeat.Monitor itself for the reason every seam this root hands across is:
	// the resolution is then exercisable against an observation a test writes down, with no server
	// behind it.
	//
	// The key is an ARGUMENT rather than something baked in at build time because a Monitor is per
	// key as much as per endpoint, and the key of an entry whose source is a command is not known
	// until that command has run — which is a thing to do on the beat goroutine, once, and to RETRY
	// on the next beat when it fails, rather than at the startup that has no business waiting on a
	// keychain for a server this session may never delegate to.
	beat func(ctx context.Context, apiKey string) heartbeat.Beat
}

// delegationWiring is this session's Sub-agent server: which entry `sub-agents-server:` names right
// now, the beat that observes it, the routing state the transcript is told about, and the two things
// the root resolves for every beat — where the model-profile match reads its user tier, and where a
// resolved target is latched.
//
// With NO entry named — the key absent, which is the DEFAULT — it holds no server: no beat, no
// second Monitor, nothing ever latched, which is behaviour identical to before routing existed
// (ADR 0045 §4's floor). The wiring itself is always present even then, because the name can arrive
// later: `servers:` is editable mid-session (ADR 0037), so "there is no Sub-agent server" is a state
// this holder moves out of rather than a reason not to exist.
//
// It is a pointer with a mutex for that same reason. The beat goroutine reads the server on every
// interval while the Update goroutine replaces it from a config reload, so the fields are genuinely
// shared — the liveSettings posture, one layer up from the latch's own lock inside the engine
// (agent.SetDelegationTarget).
type delegationWiring struct {
	mu sync.Mutex
	// server is the named entry and its beat, or nil when the key names none of the list's entries.
	server *subAgentServer
	// target is the entry name routing resolves against RIGHT NOW: the `sub-agents-server:` key at
	// composition time, and whatever a `/sub-agents-server` pick last moved it to (Retarget). It is
	// held rather than re-read off the file on every `servers:` apply because a retarget is a choice
	// made in the RUNNING session: a save that touched some other entry re-reads the whole file, and
	// a relist resolving against the file's key would revert that choice and silently re-latch the
	// old server (relist).
	target string
	// configured is the `sub-agents-server:` key as the file last read carried it, which is the only
	// thing that can tell a relist whether the FILE moved the target. A re-read whose key differs from
	// this is the human editing the key — it wins, and becomes the new target above; a re-read whose
	// key is unchanged says nothing about routing at all and leaves the live target alone.
	configured string
	// servers reports the `servers:` list as it stands NOW, which is what a retarget resolves a name
	// against: the list is editable mid-session (ADR 0037), so an entry added an hour in is as valid
	// a delegation target as one written before launch. nil ⇒ no list to resolve against, and every
	// retarget to a name refuses — the degrade a Driver that wired no live settings takes.
	servers func() []config.ServerEntry
	// missingNotice is the sentence a `sub-agents-server:` naming no entry of the current list has
	// earned — "" when the key is empty or names one. It is RENDERED where the list is known (the
	// constructor, relist) and SAID on the first observe, never at composition time: the notify seam
	// is the Bridge's, and a send before Run has bound the program is dropped on the floor.
	missingNotice string
	// generation counts REPLACEMENTS of the server above. A beat resolves off a snapshot, and an
	// edit that lands while it is in flight must not be overwritten by what the previous server's
	// observation resolved to — so a landing whose generation has moved on is dropped.
	generation int
	// routed is the routing state the notices are transitions OF: true while delegations go to the
	// Sub-agent server, false while they fall back to this session's own Upstream.
	routed bool
	// stated records that the state above has been reported at least once, which is what makes the
	// FIRST resolved state news whichever way it goes — a named server that was never reachable
	// degrades as visibly as one that stopped being.
	stated bool
	// failing and firstFailure are the current run of unusable landings against the routed server:
	// whether one is under way, and when its first failed landing was. The unavailable NOTICE waits
	// on them (noticeDebounce, land). They count network verdicts only: a refused key source and a
	// name the list does not carry are facts about the human's file and bypass them. A usable
	// landing ends the run, and so does a fallover (endFailureRun).
	failing      bool
	firstFailure time.Time
	// noticeDebounce is how long a run of unusable landings must have lasted before an
	// already-routed server is said to be unavailable; zero ⇒ delegationNoticeDebounce. A field so a
	// test can shorten what production waits a whole heartbeat.Interval for.
	noticeDebounce time.Duration
	// now is the clock the run of failures is measured on; nil ⇒ time.Now.
	now func() time.Time
	// dialectAdvised records that this server has already been advised about its missing
	// `effort-dialect:` — a fact about the ENTRY rather than about the routing state, so it is said
	// once and not again each time the box goes down and comes back (dialectAdvice).
	dialectAdvised bool
	// userProfiles reads the `model-profiles:` user tier as it stands NOW, so a profile committed
	// mid-session reaches the next beat's resolution rather than the next launch.
	userProfiles func() []profiles.Entry
	// streamIdleRoot reads the top-level `stream-idle-timeout:` as it stands NOW — the window a routed
	// child takes when its target entry states none of its own (resolveDelegationTarget) — so a
	// `/settings` edit of the key reaches the next beat's resolution, userProfiles' reason.
	streamIdleRoot func() time.Duration
	// notify puts one routing notice in front of the human, and is nil for a Driver that shows
	// nothing (a bench, a headless run) — the degrade every seam this root hands across takes.
	notify func(string)
	// keys resolves the named entry's key source. It is asked on every beat rather than once at
	// wiring time, and that is the whole reason a resolver caches: the command runs on the first
	// beat and the ten thousand after it read the answer — while a beat whose resolution FAILED
	// asks again one interval later, which is what lets a keychain the human unlocks mid-session
	// bring the Sub-agent server back without a relaunch.
	keys *config.KeyResolver
	// engine is where a resolved target is latched.
	engine delegationSetter
	// targetBinding, targetDialect and targetBound are the dial facts of the target the last
	// non-nil landing resolved — endpoint, key, model and the effort wire shape that server reads —
	// kept for the ONE reader that needs to talk to the Sub-agent server without going through the
	// engine: the out-of-band naming call a routed child's name is generated by (ADR 0068 decision
	// 2, routedBinding).
	//
	// They are recorded on a non-nil landing and never cleared, which is deliberate. A beat that
	// resolves nothing unlatches routing, so the children spawned after it are not routed and their
	// naming calls go to the session's server anyway; the one case a cleared record would change is
	// a child ALREADY running on the target when the box stopped answering the beat — and naming
	// that child on the session's server instead is the worse answer, not the safer one.
	targetBinding upstreamBinding
	targetDialect provider.EffortDialect
	targetBound   bool
	// lander resolves one move of the Sub-agents seat onto a fallback entry against the
	// configuration as it stands at the move (fallbackLander) — the session seat's own, handed in
	// by withFallback. nil ⇒ the seat has no Server fallback, whatever its entry's `fallback:` says:
	// a Driver that wired none (a bench, most tests) routes exactly as before the key existed.
	lander func() fallbackLander
	// fallback is the Sub-agents seat's Server fallback (ADR 0105): the ONE resolver every routed
	// child on this seat consults, carried on every target this wiring latches
	// (DelegationTarget.Fallback), so N routed siblings faulting on one dead server run one grace
	// window and one list walk, and announce one move. It is built from the entry the seat is on
	// when a human door puts it there (rearmLocked), and nil when that entry names no
	// `fallback:` or no lander is wired.
	fallback *seatResolver
	// hasFallenOver reports that the seat moved off the entry its resolver was built for onto one of
	// that entry's fallbacks (fallover). From then on the seat is one-way: a `servers:` save that
	// leaves the key alone keeps the fallback and the resolver that moved there, and only a human
	// door — `/sub-agents-server` (Retarget) or a save that moves the key (relist) — builds a fresh
	// resolver, which graces its primary again.
	hasFallenOver bool
}

// newDelegationWiring finds the Sub-agent server in the `servers:` list — the one name names,
// `sub-agents-server:` as it stands at composition time — and builds everything a beat on it will
// need. The list arrives as a FUNC rather than as a snapshot because the wiring outlives the launch
// it was built at: a retarget resolves its name against the list as it stands then (Retarget), and
// that list is editable mid-session (ADR 0037). With an EMPTY name
// it answers a wiring holding no server: no monitor is constructed and no target is ever pushed, so a
// session whose config says nothing about delegation routing behaves exactly as it did before
// (ADR 0045 §4's floor, and the default) until an edit says otherwise.
//
// The name is a parameter rather than something read off the session's own apogee.Config, which
// carries no such field: the key lives in the config file's own schema, so the composition root that
// resolved it passes it in — and item by item, that is the SINGLE place routing consults the key,
// which is what a future per-call parameter slots into without touching this recursion path.
//
// A name matching no entry is not a refusal: the wiring holds no server, delegations fall back to the
// session's upstream, and the notice missingNameNotice renders is said on the first observe.
//
// Nothing about a named entry can be refused here: the entry was validated as a `servers:` row
// before this seam ever saw it, and the seat's whole posture is the `bypass:` pointer — so the
// constructor cannot fail. The live siblings that install a re-read list (relist, Retarget) still
// answer an error, because a NAME can be wrong there in ways it cannot be here.
func newDelegationWiring(
	name string,
	servers func() []config.ServerEntry,
	engine delegationSetter,
	userProfiles func() []profiles.Entry,
	streamIdleRoot func() time.Duration,
	notify func(string),
	keys *config.KeyResolver,
) *delegationWiring {
	entries := servers()
	wiring := &delegationWiring{
		target:         name,
		configured:     name,
		servers:        servers,
		missingNotice:  missingNameNotice(name, entries),
		userProfiles:   userProfiles,
		streamIdleRoot: streamIdleRoot,
		notify:         notify,
		keys:           keys,
		engine:         engine,
	}
	if entry, ok := config.SubAgentsServerTarget(entries, name); ok {
		wiring.server = newSubAgentServer(entry)
	}
	// What the MODEL is told the far seat is (ADR 0069), installed here and not on a beat: these are
	// the human's own words for the box, so they are known the moment the entry is resolved and they
	// do not move again until the human moves the key. A name matching nothing installs nil — the
	// same as no key at all — because there is no entry whose description to relay.
	engine.SetDelegationSeat(delegationSeatOf(wiring.server))
	return wiring
}

// withFallback wires the Sub-agents seat's Server fallback (ADR 0105): lander resolves a move onto
// a fallback entry as the session seat's own resolver does (sessionFallback.lander), and the seat's
// resolver is built at once for the entry the wiring holds. It is called once, at composition, before
// the first beat; nil leaves the seat without one. It answers the wiring, so a composition reads as
// one expression.
func (d *delegationWiring) withFallback(lander func() fallbackLander) *delegationWiring {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.lander = lander
	d.rearmLocked(d.server)
	return d
}

// fallover re-points the Sub-agents seat at the fallback its resolver just landed on, one-way, and
// answers the fallback's Delegation target for the engine to re-latch (seatSource.landed). The
// wiring's server becomes the fallback entry — its generation advanced, so a beat in flight on the
// dead primary is dropped — and its target name follows (the file's key, d.configured, is kept), so a
// relist that leaves the key alone keeps the fallback rather than reinstalling the primary. The
// target, resolved from the beat that found the fallback answering, is not latched here: it rides
// the resolver's answer (FallbackAnswer.Target) and the engine re-latches the tree from it as the
// landing commits, so a routed child spawned before the next beat dials the fallback, not the dead
// primary (adr-0045-amend-1102). Its dial facts are recorded for the routed naming call
// (routedBinding). A target that cannot be resolved answers nil, which re-latches nothing. The seat
// the model is told about does not move: that line moves on the human doors and nowhere else (ADR
// 0069).
//
// A landing by a resolver this wiring has since replaced — a human door moved the seat while the
// walk ran — moves nothing and answers nil: the human's choice stands.
func (d *delegationWiring) fallover(from *seatResolver, landing fallbackLanding) *apogee.DelegationTarget {
	target := resolveDelegationTarget(landing.entry, landing.dial.APIKey, landing.observed,
		d.userProfiles(), d.streamIdleRoot())

	d.mu.Lock()
	defer d.mu.Unlock()
	if d.fallback != from {
		return nil
	}
	d.server = newSubAgentServer(landing.entry)
	d.target = landing.entry.Name
	d.generation++
	d.endFailureRun()
	d.hasFallenOver = true
	if target != nil {
		d.targetBinding = bindingOfTarget(target)
		d.targetDialect = target.EffortDialect
		d.targetBound = true
	}
	return target
}

// delegationSeatOf renders the installed Sub-agent server as the facts the orientation block names
// it by — the entry's name, its free-text `description:` and its `model:` PIN — and nil when no
// entry is installed, which the block reads as "there is only the session seat".
//
// The pin is relayed rather than anything a beat observed, deliberately: a pin is a per-session
// constant a human wrote down, while an observation moves when the far box loads something else, and
// a standing system message that followed it would churn per beat for a fact the model cannot act on
// (ADR 0023 §6). Availability is not here for the same reason — an unusable target is reported by
// the delegation's own result note, never by the standing prompt.
func delegationSeatOf(server *subAgentServer) *apogee.DelegationSeat {
	if server == nil {
		return nil
	}
	return &apogee.DelegationSeat{
		Name:        server.entry.Name,
		Description: server.entry.Description,
		Model:       server.entry.Model,
	}
}

// missingNameNotice answers the notice a `sub-agents-server:` name earns when the `servers:` list
// carries no entry by that name, and "" when the name is empty — the ordinary opt-out — or names one
// of them. It names what the file says AND what it could have said, because the whole defect is a
// spelling: a human who reads only "no such server" has to go and open the file to find the name
// they meant.
//
// It is a plain sentence rather than an error for the reason SubAgentsServerTarget answers false: a
// stale name never refuses to load a config, it degrades to the session's own upstream and says so.
func missingNameNotice(name string, entries []config.ServerEntry) string {
	if name == "" {
		return ""
	}
	if _, ok := config.SubAgentsServerTarget(entries, name); ok {
		return ""
	}
	configured := "none"
	if len(entries) > 0 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name)
		}
		configured = strings.Join(names, ", ")
	}
	return fmt.Sprintf("sub-agents: no servers entry named %q — delegations run on the session "+
		"server (configured: %s)", name, configured)
}

// newSubAgentServer builds the beat for one named entry. It is the step a startup and a config
// reload share, so a Sub-agent server that arrives hours into a session is assembled exactly as one
// named at launch.
//
// It cannot fail, and it reads nothing but the entry. It could fail while a seat carried a
// `mechanisms:` map of its own to validate; that key went with the catalogue it named (ADR 0076
// A6), and the seat's whole posture is now the `bypass:` pointer, whose nil-ness is an instruction
// rather than a value that can be wrong. The entry itself was already validated as a `servers:` row
// (config.ValidateServers) long before it reaches here, so the assembly has nothing left to refuse —
// and nothing to read off the session's own Config either, since ADR 0076 A2 ships the global
// reactions file only.
func newSubAgentServer(entry config.ServerEntry) *subAgentServer {
	return &subAgentServer{
		entry: entry,
		beat:  subAgentBeat(entry),
	}
}

// subAgentBeat builds the beat for one named entry: the Monitor that observes it, constructed on
// the first beat that has a key in hand and reused by every beat after it.
//
// The Monitor is the entry's dial facts' own (bindingOfEntry), so it is dialled exactly as the
// session's Monitor for the same entry would be: with its wire and with its forced `effort-dialect:`,
// which the beat's EffortSupport reports in place of what discovery detected (ADR 0060 decision 3)
// — the one place that ranking happens, so resolveDelegationTarget reads the dialect off the beat
// rather than ranking the entry's key a second time.
//
// The discovery hint it is built with is the entry's own `model:` pin, empty when it pins none — the
// session Monitor's contract verbatim (upstreamBinding.Monitor): discovery resolves the pinned id's
// window rather than the first advertised model's, and an id the server stops listing is still
// reported as configured, never replaced (ADR 0085).
//
// What is deliberately NOT settled at build time is the key. A Monitor holds the key it was built
// with for its whole life, and the key of an entry whose source is a command is not known until that
// command has run — so building the Monitor here would mean running a keychain command inside a
// `servers:` re-read, on the Update goroutine, for a server the session may never delegate to. The
// key therefore arrives per beat and the Monitor is rebuilt whenever it CHANGES, which is the same
// per-server-per-key rule a `/server` switch obeys one layer up (upstreamHolder.Swap).
func subAgentBeat(entry config.ServerEntry) func(context.Context, string) heartbeat.Beat {
	var (
		mu      sync.Mutex
		monitor *heartbeat.Monitor
		built   string
	)
	return func(ctx context.Context, apiKey string) heartbeat.Beat {
		mu.Lock()
		if monitor == nil || built != apiKey {
			monitor, built = bindingOfEntry(entry, apiKey).Monitor(), apiKey
		}
		current := monitor
		mu.Unlock()
		return current.Beat(ctx)
	}
}

// observe starts one beat on the Sub-agent server and hands back the join for it. With no Sub-agent
// server there is nothing to observe and the join is a no-op — no goroutine, no push, no latch.
//
// It is split into start-and-join because the session's beat runs in the same window: heartbeat.Interval
// is twice provider.DiscoveryTimeout by construction, so two full-budget discoveries in SERIES would be
// exactly that interval, and that package's no-overlap property rests on a beat staying strictly
// shorter than it. Run side by side they cost the longer
// of the two, so the second server is observed on the same cadence without slowing the first.
//
// What it resolves against is a SNAPSHOT taken before the goroutine starts: the entry and its beat
// travel together, so a `servers:` edit landing mid-beat cannot pair one server's observation with
// another's posture. The landing checks the generation that snapshot was taken on
// (see land), which is what keeps the edit's own push the last word.
func (d *delegationWiring) observe(ctx context.Context) func() {
	d.mu.Lock()
	server, generation, missing := d.server, d.generation, d.missingNotice
	d.mu.Unlock()
	if server == nil {
		if missing != "" {
			// The key names an entry the list does not carry. There is nothing to observe, but there
			// IS something to say, and this is the first moment it can be said: the notify seam is
			// bound by the time a beat runs and was not when this wiring was built. It goes through
			// land like every other routing sentence, so it is stated once and re-stated only when
			// the file moves it (relist).
			d.land(generation, "", nil, nil)
		}
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		// The key that server takes, resolved on THIS goroutine and before anything is observed: it
		// is what the beat authenticates with, so a Monitor built without it would report a keyed
		// grunt box permanently unreachable while the box was perfectly fine. A source that refuses
		// resolves no target — nothing is beaten, nothing is latched, and the refusal is what the
		// human is told (land below), because a delegation sent to a server this session cannot
		// authenticate against would fail in the child, far from the entry that caused it.
		apiKey, err := d.keys.Resolve(server.entry)
		if err != nil {
			d.land(generation, server.entry.Name, nil, err)
			return
		}
		observed := server.beat(ctx, apiKey)
		if observed.State == heartbeat.Throttled || observed.State == heartbeat.Loading {
			// A rate-limited model list is SILENCE, not a verdict: the server answered, it just
			// declined to answer this question now, which says nothing about whether it can take a
			// delegation. A server still loading its model is the same kind of answer — it is up and
			// will serve once the load finishes. So neither beat is landed at all — no push, no
			// notice, the failure run untouched — and the last verdict stays latched until some other
			// beat replaces it. This differs in KIND from the failure debounce below: a timeout, a 5xx
			// or a refused connection is an observation that the server is not usable, so it still
			// pushes nil at once and only its NOTICE waits (see delegationNoticeDebounce). A
			// cold-start 429 or loading reply therefore says nothing at all until some other beat
			// lands.
			return
		}
		d.land(generation, server.entry.Name,
			resolveDelegationTarget(server.entry, apiKey, observed, d.userProfiles(), d.streamIdleRoot()), nil)
	}()
	return func() { <-done }
}

// delegationNoticeDebounce is how long a run of unusable landings against an already-routed Sub-agent
// server must have lasted before the human is told it is unavailable. It is the session heartbeat's
// debounce (ADR 0024 D7) applied to the routing notice, and for the same reason: one failed beat is
// not evidence of an absent server — discovery's own timeout can elapse on a box that is merely
// saturated — and a pair of notices alternating between "unavailable" and "routing to" every
// interval tells the human nothing they can act on.
//
// It is measured in TIME, not in beats, because the Sub-agent server's beat rides the session's
// (rootWiring.beat), and that cadence is not fixed: while the session's own server is offline it
// beats every heartbeat.OfflineInterval, and a send or command refused offline beats at once. A
// count of beats would shrink with that cadence; a duration since the first failed landing does not.
//
// It debounces the NOTICE ONLY. Every unusable beat still pushes nil into the latch under the lock
// (land), so a spawn in the debounce window falls back to the session's own Upstream exactly as it
// did before: an unusable target is not an error (ADR 0045 §4), and holding routing engaged against
// a server that just failed a beat would be the one change this must not make.
const delegationNoticeDebounce = heartbeat.Interval

// land installs what one beat resolved and says so when the routing state moved.
//
// The push is unconditional — a resolved target on a usable beat, nil on an unusable one — because
// "the Sub-agent server is not answering" is exactly as much a fact about routing as "it is". The
// latch it lands in is anytime-safe (ADR 0045: deliberately never idle-gated), so a beat landing
// mid-Exchange re-points the delegations SPAWNED after it and leaves every running child alone.
//
// A landing whose generation has been superseded is DROPPED whole — neither latched nor narrated.
// It describes a server the file no longer flags, and the edit that replaced it has already pushed
// what it wanted; letting this land would restore the old server's target for a whole interval,
// which is the one thing a live edit must never leave behind.
//
// The push happens UNDER the lock, which is what ties it to the generation it was just admitted on. A
// landing that released the lock first could be overtaken in that window by a relist that unflags the
// server: the edit pushes its nil, this superseded target lands after it and wins, and — the flag
// being gone — no further beat ever comes to correct it, so routing would stay engaged against a
// server the file no longer flags. Holding the mutex across the push costs nothing, because the seam
// behind it takes one short lock of its own and calls nothing back into this holder.
//
// The NOTICE, and only the notice, is debounced: an already-routed server is said to be unavailable
// only on a failed landing at least delegationNoticeDebounce after the first failed landing of the
// current run, however often beats come, and while that run is short the routing state is left
// unmoved so nothing goes out. The push above
// is untouched by it — the nil lands on the first failed beat as it always did — so the debounce
// buys quieter notices and changes nothing about where a delegation runs.
//
// The notice, by contrast, goes out AFTER the push and OUTSIDE the lock, and both matter: a notice
// that preceded the latch would announce routing that is not in force yet, and the notice seam blocks
// until the renderer's Update loop takes it — so holding the mutex across it would park the beat
// goroutine on the very loop a config reload calls relist from.
// keyErr is the refusal the entry's key source earned, or nil — it lands exactly like an unusable
// beat (no target, delegations on the session's own server) and differs only in what the human is
// told: an unreachable server is a fact about the network, a refused key source is a fact about
// their config, and only the second one can be fixed by editing something.
func (d *delegationWiring) land(generation int, name string, target *apogee.DelegationTarget, keyErr error) {
	d.mu.Lock()
	if generation != d.generation {
		d.mu.Unlock()
		return
	}
	note := ""
	switch {
	case target != nil:
		// A usable beat is the end of any run of failures, whether or not one was ever noticed.
		d.endFailureRun()
		note = d.stateChange(name, target, keyErr)
	case keyErr == nil && d.missingNotice == "":
		// An unusable beat: the network verdict, and the only one worth debouncing. The state is
		// left UNMOVED while the run is short — stateChange is what flips d.routed, so skipping it
		// keeps the session "routed" for notice purposes even though the nil below has already
		// unlatched it — and the first failed landing once the run has lasted the debounce says it
		// once. A server never routed is exempt: its first state is news whichever way it goes.
		if !d.routed || d.failingFor() >= d.debounce() {
			note = d.stateChange(name, target, keyErr)
		}
	default:
		// A refused key source or a name the list does not carry: facts about the human's config
		// rather than about the network, so they are said on the beat that finds them.
		note = d.stateChange(name, target, keyErr)
	}
	advice := d.dialectAdvice(name, target)
	if target != nil {
		// The dial facts this landing resolved, kept for the naming call (routedBinding). It is
		// recorded beside the push rather than derived from it later because the target the engine
		// holds is behind the latch, and the latch is the ENGINE's — reading it back out to build a
		// host-side request would be the wire-silent engine handing the host its wiring back.
		d.targetBinding = bindingOfTarget(target)
		d.targetDialect = target.EffortDialect
		d.targetBound = true
		// The seat's one resolver rides every target this seat latches (DelegationTarget.Fallback):
		// a fresh value per beat, so attaching it here mutates nothing already latched. A nil
		// resolver is never stored, or the interface would hold a resolver that is not nil.
		if d.fallback != nil {
			target.Fallback = d.fallback
		}
	}
	d.engine.SetDelegationTarget(target)
	d.mu.Unlock()

	if d.notify != nil {
		if note != "" {
			d.notify(note)
		}
		// After the routing line, never instead of it: the advice is about the server the line just
		// named, and a human reading "delegates there speak this session's" first would not know
		// where "there" is.
		if advice != "" {
			d.notify(advice)
		}
	}
}

// failingFor records one unusable landing in the current run of failures, starting the run when
// none is under way, and answers how long the run has lasted. Called with d.mu held.
func (d *delegationWiring) failingFor() time.Duration {
	now := d.clock()
	if !d.failing {
		d.failing, d.firstFailure = true, now
	}
	return now.Sub(d.firstFailure)
}

// endFailureRun forgets the current run of unusable landings, so the next failure starts a new one
// and owes the whole debounce again. Called with d.mu held.
func (d *delegationWiring) endFailureRun() {
	d.failing, d.firstFailure = false, time.Time{}
}

// debounce is the wiring's notice debounce: noticeDebounce when set, delegationNoticeDebounce
// otherwise.
func (d *delegationWiring) debounce() time.Duration {
	if d.noticeDebounce > 0 {
		return d.noticeDebounce
	}
	return delegationNoticeDebounce
}

// clock reads the wiring's clock: now when set, time.Now otherwise.
func (d *delegationWiring) clock() time.Time {
	if d.now != nil {
		return d.now()
	}
	return time.Now()
}

// routedBinding answers the Upstream a ROUTED child's out-of-band naming call is built on — the
// Sub-agent server as the last landing resolved it — and false when nothing has ever landed, which
// is a session whose `sub-agents-server:` names nothing, names an entry the list does not carry, or
// has not had its first beat yet.
//
// It is a reader of this holder rather than of the engine's latch for ADR 0031's reason: the host
// resolved those dial facts, and asking the engine to hand them back so the host can build a
// request out of them would put the wiring on the wrong side of the seam. The caller falls back to
// the session's own binding on false (cmd/apogee/naming.go).
func (d *delegationWiring) routedBinding() (upstreamBinding, provider.EffortDialect, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.targetBinding, d.targetDialect, d.targetBound
}

// targetName is the `servers:` name routing resolves against right now — the file's key as the last
// re-read left it, or whatever a `/sub-agents-server` pick moved it to, and "" while nothing is
// named. It is the answer to "which entry would a run composed at this instant delegate to", which
// is what the live settings projection mirrors so a Firing raised from this session composes on the
// same name (delegationHost.Retarget, reloadServers).
//
// It reads d.target rather than d.server.entry.Name deliberately: a name the list does not carry
// installs no server, and a projection that answered "" there would silently downgrade a Firing to
// the ordinary no-key path instead of letting it render the missing-name notice the session renders.
func (d *delegationWiring) targetName() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.target
}

// stateChange folds one resolved target into the routing state and answers the notice that change is
// worth, or "" when nothing changed. Called with the mutex held.
//
// The FIRST resolution is always worth one, whichever way it goes: a human who flagged a server
// wants to know their delegations are going there, and — ADR 0042's visible degrade — wants to know
// just as much when they are not, which a state machine that only reported LOSSES would say nothing
// about for a server that was never up.
//
// Everything after that is transitions only. The model is deliberately not part of the state: a
// grunt box reloaded with another model keeps taking the delegations it was taking, and re-stating
// the routing on every model swap would edge back towards the per-spawn narration ADR 0045 §4 rules
// out.
func (d *delegationWiring) stateChange(name string, target *apogee.DelegationTarget, keyErr error) string {
	routed := target != nil
	if d.stated && routed == d.routed {
		return ""
	}
	d.routed, d.stated = routed, true
	// The sentence itself is not this holder's: an unattended run resolves the same four states with
	// no holder at all (firingConfig), and one routing vocabulary spoken by two Drivers is what
	// ADR 0031's parity means. What stays here is the STATE machine — which changes are worth saying.
	return delegationStateNotice(name, target, d.missingNotice, keyErr)
}

// delegationStateNotice renders one resolved routing state as the sentence the human is told, and it
// is the single source of the four sentences routing can say: where delegations are going, a key
// naming no entry, a config the run could not act on, and a server that cannot take them.
//
// It is a free function rather than a method because BOTH Drivers that resolve routing say these
// words. The session resolves a state every beat and says only the changes (stateChange above); an
// unattended run resolves exactly one state, at composition time, and says it once (firingConfig) —
// and a second copy of the vocabulary is how one Driver ends up telling a human something the other
// never would.
//
// missing is the held missing-name sentence, "" when the name is empty or names an entry. configErr
// is a refusal the run could not route AROUND — the entry's key source — carried through whole
// rather than summarized: it is the only place the human
// is told why a server they flagged is taking no delegations, and "unavailable" would send them
// looking at a network that is working.
func delegationStateNotice(
	name string,
	target *apogee.DelegationTarget,
	missing string,
	configErr error,
) string {
	switch {
	case target != nil:
		return "sub-agents: routing to " + name + " (" + target.Model + ")"
	case missing != "":
		// A key naming no entry, which is a fact about the FILE rather than about a server: the
		// session HOLDS it rather than recomputing it, because the list it was rendered against is
		// the one the human would have to fix, and relist re-renders it whenever that list moves.
		return missing
	case configErr != nil:
		return "sub-agents: delegations run on the session server — " + configErr.Error()
	default:
		return "sub-agents: " + name + " unavailable — delegations run on the session server"
	}
}

// dialectAdvice answers the advice a routed target that names NO effort dialect is worth, and ""
// otherwise — including for every unusable beat, which has no target and therefore no dialect to
// be missing. Called with the mutex held.
//
// A flagged server that advertises no passive tell (ADR 0060 §3) and pins no `effort-dialect:`
// leaves its delegates speaking the SESSION server's shape: an effort intent expressed for the
// orchestrator's box, sent to a box that reads another field. That is the very bug class this seam
// exists to close, and without the key it is unavoidable — the engine has nothing better to speak
// there, and the parent's shape is what a routed child has always spoken. So this ADVISES rather
// than announcing a loss, and it names the remedy the operator can actually apply.
//
// It is said ONCE per flagged server rather than per state change: it describes the human's file,
// not the server's availability, so a box that goes down and comes back has changed nothing they
// could act on. relist forgets it with the rest of the routing state when the flag moves, so the
// next server advises for itself.
func (d *delegationWiring) dialectAdvice(name string, target *apogee.DelegationTarget) string {
	if d.dialectAdvised || target == nil || target.EffortDialect != provider.EffortDialectNone {
		return ""
	}
	d.dialectAdvised = true
	return "sub-agents: " + name + " advertises no thinking-effort dialect — " +
		"delegates there speak this session's; set effort-dialect: on its entry"
}

// relist re-resolves the wiring against the `servers:` list as it now stands and the
// `sub-agents-server:` name that list is read with — the Sub-agent server's half of ADR 0037's live
// apply, reached from the same reloadServers every other `servers:` re-read goes through
// (wire_settings.go), whether the edit came from the `/settings` pane or from the watcher noticing
// the file changed under it (ADR 0041).
//
// name is the key the FILE now carries, and it is passed in because the file is the source of both
// halves: the key and the list are re-read together, so an edit that renames the target entry and
// re-points the key in one save resolves as one act.
//
// What it re-resolves against, though, is the LIVE target (d.target), which the file's key only moves
// when the file's key MOVED. A `/sub-agents-server` pick retargets the running session without
// touching the file, and every `servers:` save re-reads the whole file — so a relist that took the
// file's key as gospel would revert that pick, and re-latch the old server, on the next save about
// some entirely unrelated entry. The comparison against d.configured is what tells the two apart:
// a key that changed is the human editing routing and wins; a key that did not is not about routing.
//
// Four things a file can do to routing, and each is answered where the human would expect:
//
//   - NAMES an entry ⇒ it is assembled and observed from the next beat on. Nothing is latched here,
//     because nothing has been observed yet; the first beat says whether it is usable.
//   - CLEARS the name, or the named entry LEAVES the list ⇒ the beat stops and the latch is cleared
//     NOW rather than at the next beat. Routing ends when the file says it ends, and a target left
//     latched for another interval would keep sending delegations to a server that is no longer the
//     Sub-agent server.
//   - RE-POINTS the name at another entry ⇒ both of the above, in that order, for that same reason.
//   - EDITS the named entry in place ⇒ the new pins and posture are installed and the NEXT beat
//     resolves against them (never later than that, which is the freshness the plan requires).
//     Routing is not interrupted and the state is not re-stated: it is the same server, still
//     taking the same delegations, and nothing about that changed for the human to be told.
//
// A name that now matches nothing re-renders the missing-name notice and forgets the routing state,
// so the next beat says it once — and a list edited elsewhere while the name is still missing
// re-renders the SAME sentence, which is not news and is not said again.
//
// It is validate-then-commit, like every other live re-read: a re-read list that could not be
// installed returns the error with NOTHING installed, so the session keeps routing exactly as it
// did while the human fixes the file. A list whose Sub-agent server is untouched — the common
// case, since most `servers:` edits are about some other entry — is a comparison and no work at all.
func (d *delegationWiring) relist(name string, entries []config.ServerEntry) error {
	d.mu.Lock()
	current, said, target := d.server, d.missingNotice, d.target
	// A save that moves the key is a human door (ADR 0069): it re-points the seat whether or not it
	// had fallen over, and its resolver is built afresh below, so the seat it lands on graces its
	// own primary again.
	hasKeyMoved := name != d.configured
	if hasKeyMoved {
		target = name
	}
	d.mu.Unlock()

	entry, found := config.SubAgentsServerTarget(entries, target)
	missing := missingNameNotice(target, entries)

	if !found && current == nil && missing == said {
		// A file that named no reachable entry before still names none, and says the same. The key
		// it now carries is still recorded, or the NEXT save would read as a move it is not.
		d.adopt(name, target)
		return nil
	}
	if found && current != nil && reflect.DeepEqual(current.entry, entry) {
		d.adopt(name, target)
		if hasKeyMoved {
			d.mu.Lock()
			d.rearmLocked(current)
			d.mu.Unlock()
		}
		return nil // the edit was somewhere else in the list
	}

	var next *subAgentServer
	if found {
		next = newSubAgentServer(entry)
	}
	// Whether what is LATCHED still describes the named server. An entry edited in place still
	// does — same name, same endpoint, so the delegations in flight are going to the right box and
	// only the pins and posture the next beat reads have moved.
	stale := current != nil && (next == nil || next.entry.Name != current.entry.Name ||
		next.entry.Endpoint != current.entry.Endpoint)

	d.mu.Lock()
	d.server = next
	d.generation++
	d.missingNotice = missing
	d.configured, d.target = name, target
	// The seat's resolver is rebuilt for the entry installed — on a key move, and on an edit of a
	// seat still on its primary, so the edited `fallback:` list is the one walked — and kept on a
	// seat that has fallen over, whose save about the fallback entry must not undo the move.
	if hasKeyMoved || !d.hasFallenOver {
		d.rearmLocked(next)
	}
	// The far seat's display facts follow the entry, because they ARE the entry: a re-pointed key
	// describes another box, an edited entry may have re-worded its own `description:`, and a name
	// that went missing has nothing left to describe. It is pushed on this path only — the two early
	// returns above are the cases where the installed entry did not move, so there is nothing to
	// restate (ADR 0069: the line moves on the human doors and nowhere else).
	d.engine.SetDelegationSeat(delegationSeatOf(next))
	if stale || missing != said {
		// The state is forgotten rather than reported: a server the file stopped naming is not a
		// server that became unavailable, and the human reading the notice is the one who just
		// edited it. Forgetting is what lets the NEXT server announce itself on its first beat —
		// and advise about its OWN missing dialect, which is why that latch is forgotten with it.
		// A name that went missing is forgotten for the same reason, so its notice is said once.
		d.routed, d.stated, d.dialectAdvised = false, false, false
	}
	if stale {
		// UNDER the lock, for the reason land's own push is (see land): a clearing push released
		// first can be overtaken by a beat landing on the generation this edit just bumped, and the
		// nil would then be the last word over a target the new server just resolved — with no
		// further beat coming to correct it until the next interval.
		d.engine.SetDelegationTarget(nil)
	}
	d.mu.Unlock()

	return nil
}

// rearmLocked builds the seat's resolver afresh for server and forgets any fallover: the seat is on
// the entry a human door chose, and that entry's own `fallback:` list — or none — answers its next
// fault. The resolver is nil when no lander is wired, no server is installed, or its entry names no
// `fallback:`. The grace window beats the primary through server's own beat with the key its entry
// resolves to at the fault; each landing re-points this wiring at the fallback it landed on
// (fallover), so the seat's beats watch the fallback from then on. Every landing is routed, whatever
// lander was wired (newSeatResolver's subAgentsSeat), so a rehomed child binds its window, working
// window and reserve share as the target fallover answers for later spawns does
// (resolveDelegationTarget), never under the session's root pins. Called with the mutex held.
func (d *delegationWiring) rearmLocked(server *subAgentServer) {
	d.fallback = nil
	d.hasFallenOver = false
	if d.lander == nil || server == nil {
		return
	}
	entry, keys := server.entry, d.keys
	d.fallback = newSeatResolver(subAgentsSeat, seatSource{
		primary: entry,
		recovered: func(ctx context.Context) bool {
			apiKey, err := keys.Resolve(entry)
			if err != nil {
				return false
			}
			return server.beat(ctx, apiKey).State == heartbeat.Up
		},
		lander: d.lander,
		landed: d.fallover,
	})
}

// adopt records what a relist that installed NOTHING still learned: the key the file now carries,
// and the name routing goes on resolving against. Only the pair matters — the next relist reads the
// key against the one recorded here to tell a human editing routing from a save about anything else
// — so a relist that returned early records it exactly as one that installed a server does.
func (d *delegationWiring) adopt(configured, target string) {
	d.mu.Lock()
	d.configured, d.target = configured, target
	d.mu.Unlock()
}

// Retarget moves this session's delegations onto the `servers:` entry NAME names — the
// `/sub-agents-server` pick's whole act, and the one seam through which routing changes without the
// file changing first.
//
// It is deliberately not idle-gated, like the latch underneath it (ADR 0045): the pick is allowed
// while the agent runs, and what it moves is where the delegations spawned AFTER it go. Children
// already in flight are untouched by construction — a spawn snapshots its target, so nothing here
// can reach one.
//
// It refuses a name the list does not carry, and that is the one place this seam differs from the
// FILE's key (missingNameNotice, which degrades to the session's own server and says so). A name in
// a config file is a thing written once and read for months, so refusing to load over it would be a
// hostage-taking; a name handed to this seam comes from a human picking a row in this session, and
// the honest answer to a row that names nothing is to say so and change nothing. Anything else this
// seam could not install is refused for the same reason and returned whole — the reload rule
// (relist), so a defective posture never lands half-installed.
//
// An EMPTY name is not a refusal but the opt-out: routing stops and delegations run on this session's
// own Upstream, which is the behaviour of a config that names no Sub-agent server at all.
//
// What it does NOT do is announce anything. The nil push below unlatches the old server immediately —
// a delegation spawned in the seconds after the pick must not still go to the box the human just
// moved off — and the routing state is FORGOTTEN with it, so the new server's first beat says where
// delegations are going exactly once, through the same notify path every other routing change uses
// (stateChange). Saying it here as well would state routing that is not in force yet.
func (d *delegationWiring) Retarget(name string) error {
	var next *subAgentServer
	if name != "" {
		var entries []config.ServerEntry
		if d.servers != nil {
			entries = d.servers()
		}
		entry, found := config.SubAgentsServerTarget(entries, name)
		if !found {
			return fmt.Errorf("no servers entry named %q", name)
		}
		next = newSubAgentServer(entry)
	}

	d.mu.Lock()
	d.server, d.target = next, name
	d.generation++
	// A human door: the picked entry's own resolver, fresh, so a seat that had fallen over and is
	// picked back onto its primary graces that primary again rather than staying fallen over.
	d.rearmLocked(next)
	// The seat the model is told about moves WITH the pick, and this is the human door ADR 0069 says
	// the Delegations line moves on: the description the next request renders is the one belonging to
	// the entry the delegations now go to, and the opt-out leaves only the session seat named.
	d.engine.SetDelegationSeat(delegationSeatOf(next))
	// The name came from this session rather than from the file, so there is no stale-name sentence
	// to hold: the only name this seam accepts is one the list carries, or none at all.
	d.missingNotice = ""
	d.routed, d.stated, d.dialectAdvised = false, false, false
	// UNDER the lock, for the reason land's own push is (see land): a clearing push released first
	// can be overtaken by a beat landing on the generation this pick just bumped, and the nil would
	// then be the last word over a target the picked server just resolved — leaving the session
	// unrouted until the next beat corrects it.
	d.engine.SetDelegationTarget(nil)
	d.mu.Unlock()

	return nil
}

// resolveDelegationTarget turns one observation of the Sub-agent server into the spec a routed spawn
// is built from, and nil when that server cannot take a delegation right now.
//
// Every field is PIN-else-OBSERVE, which is the whole of ADR 0045 decision 4 and the same rank order
// the session's own bindings already follow: the file's pin is a statement about the server that
// discovery may not overrule, the beat answers whatever the file left open, and the last rank is the
// honest floor. So `model:` outranks the model the beat found bound, `context-window:` outranks the
// window /props reported, and `parallel-agents:` outranks the slot count, which outranks the entry's
// own default width (four for a keyed entry, one otherwise) — those last through
// config.ResolveParallelAgents itself, so the Sub-agent server's width is resolved by the very
// function the session's own cap is resolved by (ADR 0039: one width everywhere). The effort dialect
// is the one field whose pin is ranked BEFORE it gets here: observed is a beat of the entry's own
// Monitor (bindingOfEntry), which already reports the forced `effort-dialect:` over the tell it
// detected, so the dialect is read off the beat as it stands.
//
// Two facts make a target UNUSABLE, and both mean the same thing to the caller: a beat that could not
// read the server at all, and a beat on a server with no model bound and no pin to name one. Neither
// is an error — an unreachable server is a finding (heartbeat.Beat) — so the answer is nil, the
// fallback, and the delegations run on the session's own Upstream with the session's posture.
//
// The POSTURE is copied across untranslated on purpose: `bypass:` is the entry's own pointer, whose
// nil-ness IS the inherit-versus-replace instruction, and it is the seat's ONLY posture since the
// Reaction core landed — the per-seat `mechanisms:` map went with the catalogue it named (ADR 0076
// A6). It is not a per-beat resolution either, because it is not something a server can be observed
// to have.
func resolveDelegationTarget(
	entry config.ServerEntry,
	apiKey string,
	observed heartbeat.Beat,
	userProfiles []profiles.Entry,
	streamIdleRoot time.Duration,
) *apogee.DelegationTarget {
	if observed.State != heartbeat.Up {
		return nil
	}
	model := entry.Model
	if model == "" {
		model = observed.ActiveModel
	}
	if model == "" {
		return nil
	}
	window := int(entry.ContextWindow)
	if window <= 0 {
		window = observed.ContextWindow
	}
	// The shape the grunt model speaks the wire in, matched on the model that just resolved (ADR
	// 0044). The notice half of the match is deliberately dropped: it explains a built-in match of
	// the model the HUMAN is looking at, and this resolution re-runs on every beat on a model
	// they are not — a beat is no place to repeat a sentence.
	profile, _ := resolveModelProfile(model, userProfiles)
	// The wire shape this server reads a thinking-effort intent in, taken off the beat alone (ADR
	// 0060 §3): the entry's forced `effort-dialect:` already outranked the tell discovery saw inside
	// the Monitor that took it (bindingOfEntry's Monitor, forceEffortDialect), so ranking the key
	// again here would be a second copy of one rule. With neither a forced dialect nor a tell the
	// zero says this target names none — a routed child then keeps the session's own shape
	// (subagent.go), which is what dialectAdvice tells the human about.
	dialect := providerEffortDialect(observed.EffortSupport.Dialect)
	// The entry's dial facts: its endpoint; the key the beat above just authenticated with,
	// resolved from the entry's key source by the caller — the child talks to the same server, with
	// the same credential, and cannot be handed a source it would have to run again for itself; the
	// protocol that server speaks — the entry's `wire:` key as written (ADR 0078), the same value
	// the beat above was dialled under, so a routed child dials with it and never with the session
	// server's; and its `request-extra:` passthrough (ADR 0085), carried as written — "" included,
	// so a child routed to an entry that names none never sends the session server's keys. The
	// entry's `price:` rides the same binding (ADR 0093), the unpriced zero included, so a routed
	// child's calls are priced at the server it dials and never at the session server's rate.
	dial := bindingOfEntry(entry, apiKey)
	// And how long a stream from that server may sit silent: the entry's own `stream-idle-timeout:`
	// over the root key (config.ResolveStreamIdleTimeout). Unlike the bounds below it IS resolved
	// over the top-level key, because that key is no statement about the session's server — it is
	// the run's default silence bound — and the target always states the result, so a routed child
	// is never left on the window the parent's own server resolved.
	dial.StreamIdleTimeout = config.ResolveStreamIdleTimeout(entry.StreamIdleTimeout, streamIdleRoot)
	target := dial.delegationTarget()
	// The entry's name, so the routed child's Config names the server it actually dials.
	target.ServerName = entry.Name
	target.Model = model
	target.ContextWindow = window
	// The entry's `working-window:` bound, carried as written and NOT resolved over the top-level
	// key: that key describes the session's own server, and this one is another box whose room a
	// number sized for the orchestrator's window has no business fencing. There is no observed half
	// either — a server reports no working room — so an absent key stays 0 and a delegation there
	// works in the whole window resolved above (subagent.go).
	target.WorkingWindow = int(entry.WorkingWindow)
	// The entry's `max-output-tokens:` pin, carried as written (ADR 0046). There is no observed half
	// to fall back to — a server advertises no reply ceiling — so an absent key stays 0 and the
	// child derives its cap from the window resolved above.
	target.MaxOutputTokens = int(entry.MaxOutputTokens)
	// The entry's `response-reserve:` override, carried as written. There is no observed half here
	// either — a server reports no split — and no top-level rank to resolve against, on purpose: an
	// entry that states no share leaves the child on the share the PARENT resolved, which already IS
	// the top-level key when nobody overrode it (subagent.go).
	target.ResponseReserveFraction = entry.ResponseReserve
	target.ParallelAgents = config.ResolveParallelAgents(int(entry.ParallelAgents), observed.TotalSlots,
		config.DefaultParallelAgents(entry))
	target.Profile = profile
	target.EffortDialect = dialect
	target.Bypass = entry.Bypass
	return &target
}
