package main

// The composition root's own verbs, lifted out of wire.go by concern (ADR 0043).
//
// The five seams the renderer drives that are not a holder and not a projection: what an observed
// model change implies, what a beat carries past on its way to the display, and the three ways a
// session arrives on — or records — an Upstream. Each was a closure over runRoot's locals and is now
// a method over the same values held on the wiring, which is the only difference: they run where
// they always ran (the Update goroutine, or the TUI's beat goroutine for [rootWiring.beat]), they
// resolve what they always resolved, and they refuse before they touch the engine exactly as before.

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/airiclenz/apogee/internal/config"
	"github.com/airiclenz/apogee/internal/heartbeat"
	"github.com/airiclenz/apogee/internal/provider"
	"github.com/airiclenz/apogee/internal/tui"
)

// rebind is the composition root's half of an observed model change. The TUI decides WHEN (at idle,
// or at the exchange-terminal boundary), this decides WHAT — because every input to the decision is
// config the binary owns (the per-model system prompt, ADR 0023; the window pin) and the engine mutators are the binary's to drive. It runs on the Update goroutine,
// at a quiescent boundary Agent.Rebind demands, so nothing here needs a
// lock of its own. A resolution error returns WITHOUT touching the engine, and Agent.Rebind is
// itself validate-then-commit, so a refused rebind leaves the session bound exactly where it was.
//
// effortDialect is the one input it does NOT decide: detection is passive and belongs to the beat
// (ADR 0060), so the observation is forwarded onto the spec verbatim.
func (w *rootWiring) rebind(model string, window int, effortDialect provider.EffortDialect) (tui.RebindResult, error) {
	// What the beat could name about the server itself — its own window, remembered before that is
	// resolved against the pin, and the effort wire dialect it reads a thinking-effort intent in
	// (ADR 0060). Both are remembered for one reason: a later `/settings` EDIT re-drives this seam
	// with no beat of its own, and it has to re-state the server's facts rather than clear them — a
	// cleared window pin binds the discovered window rather than unbinding it (ADR 0024), and a
	// dialled server stays dialled.
	w.live.observe(window, effortDialect)
	base, pinnedWindow, outputCap := w.live.rebindInputs(w.holder.Binding())
	spec, bindingNotices, err := rebindSpecFor(base, w.roots, model, window, pinnedWindow, outputCap)
	if err != nil {
		return tui.RebindResult{}, err
	}
	// What the resolution decided about the model — a built-in profile match, the roster deltas it
	// brings, the trusted-hint line below — is a record of the binding: each notice names its kind,
	// and the TUI's own table classes these routine, so the session's first-contact beat gathers them
	// into the start-up session log. Only the refusal the human may have to act on is a loud kind.
	notices := make([]tui.Notice, 0, len(bindingNotices)+2)
	for _, text := range bindingNotices {
		notices = append(notices, tui.Notice{Text: text, Kind: tui.NoticeModelBinding})
	}
	// The wire shape this server reads a thinking-effort intent in, forwarded from the observation
	// rather than resolved here (ADR 0060): detection is the heartbeat's, so this root has nothing to
	// add to it, and the spec is the channel every other server-scoped fact already takes. The zero
	// is the honest answer for a server that advertises no dial — it keeps the historical
	// `chat_template_kwargs` shape, reproducing the request bytes that predate the dialect seam.
	spec.EffortDialect = effortDialect
	// The bound entry's `price:` (ADR 0093), restated on every spec for the reply ceiling's reason:
	// it has no engine setter of its own, so a `price:` edited on the entry the session is on reaches
	// the engine through this same rebind (setServers reports the move that drives it), and every
	// call recorded after the commit is priced at the new rate.
	price := w.live.price()
	spec.Price = &price
	// The model a session runs is now the id the human configured even when the server never
	// advertised it (provider's trusted-hint resolution), so the binding that lands on such an id
	// says so — once, here, where the beat that resolved it and the window it actually bound are
	// both in hand. It joins the rebind's other notices rather than printing itself: a notice is
	// something the transcript tells the human, and this seam already has that channel.
	if notice := hintNotice(spec.Model, w.hints.gradeFor(model), window, spec.MaxContextTokens); notice != "" {
		notices = append(notices, tui.Notice{Text: notice, Kind: tui.NoticeTrustedHint})
	}
	if err := w.engine.Rebind(spec); err != nil {
		return tui.RebindResult{}, err
	}
	// The profile's roster axis takes effect HERE, in the composition root, because the engine's own
	// re-compose seam stands down under the registry this root injects (ADR 0057's Bounds: the host
	// that assembles the set folds its deltas in where it builds). It runs after the binding has
	// COMMITTED, so a refusal from the swap door is a notice and never a failed rebind — the model
	// did switch, and reporting a switch that happened as one that did not would be the worse lie.
	// SwapTools can only refuse mid-Exchange, which the boundary the TUI rebinds at (ADR 0024) rules
	// out; the line says the tools did not move and when they will.
	if err := w.toolSet.setProfileRoster(spec.Profile.Tools, w.engine); err != nil {
		notices = append(notices, tui.Notice{Text: fmt.Sprintf(
			"tools: the profile roster for %s was not applied (%v) — it applies at the next model switch",
			spec.Model, err), Kind: tui.NoticeRosterUnapplied})
	}
	// Session metadata follows the wire: a session that switched models mid-conversation is
	// listed under the model it ends on, which is the one its last Turns actually ran against. The
	// window goes with it, for the opening frame of the next live Event journal born.
	w.host.SetModel(spec.Model, spec.MaxContextTokens)
	// And so does discovery: the hint is "which of the served models do I mean", a property of
	// the binding rather than of the launch. Re-stating it on every commit keeps the next beat
	// measuring the model the session now runs as "nothing new" — without it a server serving
	// both the old and the new id would resolve the stale config hint and this very seam
	// would bind straight back to it on the next beat. Through the holder, so the hint lands on
	// whichever server the session is currently on.
	w.holder.SetModel(spec.Model)
	return tui.RebindResult{
		Model:         spec.Model,
		ContextWindow: spec.MaxContextTokens,
		Notices:       notices,
	}, nil
}

// beat is the discovery half of the Parallel agents cap (ADR 0039 decision 2), wrapped around the
// beat the TUI already runs rather than probing for itself: `total_slots` rides the observation the
// heartbeat lands every Interval (ADR 0024 — no new beat machinery), and this is the composition
// root reading it on the way past. An unpinned server therefore widens from serial to its own slot
// count within one beat of being bound, and narrows again if the operator restarts it smaller; a
// pinned one is unmoved, because the pin outranks discovery.
//
// It runs on the TUI's beat goroutine, which is safe on both sides: the holder has its own mutex
// and the engine seam behind it is the anytime-safe class (Agent.SetParallelAgents). The Beat is
// returned untouched — the renderer sees exactly what the server said.
func (w *rootWiring) beat(ctx context.Context) heartbeat.Beat {
	// The Sub-agent server's own observation rides the SAME cadence (ADR 0045): one beat every
	// Interval, on the goroutine the renderer already opened for this one, so routing needs no clock
	// of its own. It is started before the session's and joined after it — side by side rather than
	// in series, which is what keeps two full-budget discoveries from adding up to the interval
	// itself (delegation.go). With no Sub-agent server configured the join is a no-op and no second
	// beat happens at all.
	joinDelegation := w.delegation.observe(ctx)
	observed := w.holder.Beat(ctx)
	w.caps.observe(observed.TotalSlots)
	// And the same reading catches the other thing only discovery can say: HOW the configured id
	// resolved against the advertised list, remembered here so the rebind this beat may trigger can
	// explain an unadvertised model without re-deriving the match.
	w.hints.observe(observed.ActiveModel, observed.Resolution)
	// And the second observation is collected before this beat counts as landed: the TUI re-arms the
	// cadence from a RETURNED beat, so joining here is what keeps the two servers on one clock rather
	// than letting the delegation beat drift into the next interval.
	joinDelegation()
	return observed
}

// switchServer is the composition root's half of `/server`. The TUI decides WHEN (at idle, on an
// explicit act by the human), this decides everything the move touches — because a server is an
// endpoint, a key, and a discovery hint, and all three are config the binary owns. It runs on the
// Update goroutine at the quiescent boundary Agent.SwitchUpstream demands, and opens no connection
// of its own: the first BEAT is what discovers the new server.
//
// All this adds to the shared fold is RESOLUTION, and it comes first: a name that resolves to
// nothing never reaches the engine, so the session is left exactly where it was. Past it, the move
// is one kind of arrival (arrive): the mover's whole-session move, then the launcher's follow.
func (w *rootWiring) switchServer(name string) (tui.ServerSwitchResult, error) {
	entry, err := findServer(w.live.choices(w.opts), name)
	if err != nil {
		return tui.ServerSwitchResult{}, err
	}
	return arrive(w, func() (tui.ServerSwitchResult, config.ServerEntry, error) {
		result, err := w.mover.move(entry)
		return result, entry, err
	})
}

// followFallback is the composition root's half of a session-seat Server fallback (ADR 0105): the
// engine has already rehomed onto the fallback named mid-Turn, and this is the other kind of arrival
// (arrive) — the mover follows it with everything the shared arrival touches, the landing's
// observation included (sessionMover.fallover), and the launcher follows the fallback's entry, so
// `/model`, `/stop-server` and `/unload-model` act on the server the session is now on.
func (w *rootWiring) followFallback(name string) (tui.ServerFallbackResult, error) {
	return arrive(w, func() (tui.ServerFallbackResult, config.ServerEntry, error) {
		return w.mover.fallover(name)
	})
}

// arrive is the one tail both kinds of arrival onto a `servers:` entry share — a human `/server`
// move (switchServer) and a session-seat fallover (followFallback): the mover's step first, then the
// launcher follows the entry that step arrived on, off when the entry names no config and on against
// its own `llama-launcher:` key when it does. step is the kind's own mover step, answering what the
// display adopts beside the entry it reached.
//
// The launcher install sits HERE, and never inside the mover's shared fold (sessionMover.arrive): a
// Launch profile load reaches that fold directly, possibly onto an endpoint no entry names, and must
// leave the integration exactly as it found it (launcherPath.follow carries the reasoning). And it
// runs only after the step SUCCEEDED, so a refused arrival leaves the launcher where the session
// still is.
//
// It is a function rather than a rootWiring method only because a method cannot carry the type
// parameter that lets each kind keep its own result type.
func arrive[R any](w *rootWiring, step func() (R, config.ServerEntry, error)) (R, error) {
	result, entry, err := step()
	if err != nil {
		var none R
		return none, err
	}
	w.launcherPath.follow(entry)
	return result, nil
}

// recordServerChoice is the composition root's half of ADR 0036 decision 2 — the `server:` key this
// session's last deliberate choice becomes, so the NEXT session starts where this one ended without
// asking. It is spliced into the same config.yaml every other write goes through (the ADR 0035
// writer, extended by 0036 to this key), which is why it lives beside the two verbs above rather
// than in the renderer: the file, the path, and the registry that says the key may be written are
// all the binary's.
//
// The CONFIGURED check is the whole of the decision, and it is a name lookup in the file's own
// list rather than in the switchable choices: the one row those two lists differ by is the
// synthesized ephemeral startup (upstreamChoices), which names no entry and must never be
// written back as one. A move onto it — like a launcher profile's server, which never reaches
// this seam at all — is skipped SILENTLY: false with no error, which the renderer states by
// saying nothing about a recording.
func (w *rootWiring) recordServerChoice(name string) (bool, error) {
	if !configuredServer(w.live.serverList(), name) {
		return false, nil
	}
	if _, err := config.SaveConfigSetting(filepath.Join(w.roots.config, "config.yaml"), "server", name); err != nil {
		return false, err
	}
	return true, nil
}

// recordSubAgentsServerChoice is that same act for the DELEGATION target — the `sub-agents-server:`
// key a `/sub-agents-server` pick becomes, so the next session routes its sub-agents where this one
// ended without being asked (ADR 0045, ADR 0036 decision 2's shape).
//
// The CONFIGURED check is the neighbour's, name for name and list for list: the picker offers the
// file's own entries, so a name that is not one of them is a name the file cannot be made to carry,
// and it is skipped SILENTLY (false, no error) rather than refused. That covers the one race the
// check exists for — an entry deleted between the offer and the accept — and it is why the check is
// made here and not at the picker: only this layer reads the file.
//
// The EMPTY name is the one name that is not looked up, because it names no entry on purpose: it is
// the picker's `auto` row — the opt-OUT — and what it records is the ABSENCE of the key, so the next
// session picks its target the way one that was never told picks one. It is not skipped: it CLEARS
// the key and reports written (true, no error), and a file that never set the key is already at that
// default, which is a no-op rather than a failure (config.ResetSubAgentsServer's own rule).
//
// It writes through a splice of its own rather than through SaveConfigSetting, because the key's
// registry row is deliberately NOT editable: a KindServer row the settings pane could take ⏎ on would
// route into the `/server` switch and move the SESSION (registry.go), so the pane shows the key
// read-only and this verb is the single surface that writes it — and, for the same reason, the single
// surface that clears it (config.SaveSubAgentsServer, config.ResetSubAgentsServer).
func (w *rootWiring) recordSubAgentsServerChoice(name string) (bool, error) {
	path := filepath.Join(w.roots.config, "config.yaml")
	if name == "" {
		if err := config.ResetSubAgentsServer(path); err != nil {
			return false, err
		}
		return true, nil
	}
	if !configuredServer(w.live.serverList(), name) {
		return false, nil
	}
	if err := config.SaveSubAgentsServer(path, name); err != nil {
		return false, err
	}
	return true, nil
}

// recordModelChoice is the composition root's half of remembering a MODEL pick — the `model:` key on
// the entry this session is on, so the next session there comes back on the model this one ended on
// without being asked. It sits beside recordServerChoice because it answers the same kind of question
// in the same place: which entry is this session on, and may apogee write this key onto it. Neither is
// the renderer's to answer, and neither can be answered without the file.
//
// Three skips and no fourth, every one of them SILENT (false, nil), because none is a failure:
//
//   - `remember-model:` is off (an explicit `false`). The toggle gates the write as well as the boot
//     restore, so a session nobody asked to be remembered writes nothing at all — asked of the LIVE
//     holder rather than of the launch snapshot, so a flip in `/settings` governs the very next pick.
//   - the session is on no configured entry (boundEntry). That is the synthesized ephemeral
//     `--endpoint` startup, and a session a Launch profile moved onto a server the file does not list:
//     there is no entry to splice, and inventing one would be config nobody wrote.
//   - the entry is LAUNCHER-FRONTED. `model:` on such an entry is a deliberately empty discovery hint
//     (sessionMover.move), because a Launch profile's name is not a wire model id; that class of
//     server remembers its choice as `launch-profile:` instead, through its own seam.
//
// Past those, the write goes through the same splice writer every other key uses, so the comments and
// every sibling entry come back exactly as the human left them. The write is apogee's own, so the
// external-edit baseline is re-taken after it (ADR 0041 decision 8): `servers` is a key the watcher
// reports, and without the re-take the pick would come back as "config changed on disk".
func (w *rootWiring) recordModelChoice(model string) (bool, error) {
	if !w.live.remember() {
		return false, nil
	}
	entry, ok := w.live.boundEntry()
	if !ok || strings.TrimSpace(entry.LlamaLauncher) != "" {
		return false, nil
	}
	if err := config.SaveServerEntrySetting(
		filepath.Join(w.roots.config, "config.yaml"), entry.Name, "model", model); err != nil {
		return false, err
	}
	w.refreshBaseline()
	return true, nil
}

// recordLaunchProfile is the launcher class's half of the same remembering — the `launch-profile:`
// key on the entry this session ACTUATES through, so the next session there comes back on the Launch
// profile this one loaded. It sits beside recordModelChoice because it answers that seam's question
// for the class of server that seam deliberately skips: a launcher-fronted entry's `model:` is an
// empty discovery hint, and what such a server remembers is the profile that loads its model.
//
// The entry it writes onto is the ACTUATING one, which is why it asks the launcher path holder rather
// than the session's binding: a load can follow a profile onto a server no `servers:` entry names, and
// the session that just used the launcher is still using the entry whose `llama-launcher:` key it
// followed there. That name is installed with the path itself (launcherPath.follow), so the two can
// never disagree about which entry the integration belongs to.
//
// Two skips, both SILENT (false, nil) because neither is a failure: the `remember-model:` toggle is
// off — asked of the live holder, so a `/settings` flip governs the very next load — or there is no
// actuating entry to write onto. The second covers a session whose launcher is off, and one whose entry
// has since left the file: what the list holds NOW is what the splice can address, and a name it no
// longer carries is nothing to invent an entry for.
//
// A write re-takes the external-edit baseline, for recordModelChoice's reason.
func (w *rootWiring) recordLaunchProfile(profile string) (bool, error) {
	if !w.live.remember() {
		return false, nil
	}
	name := w.launcherPath.entry()
	if name == "" || !configuredServer(w.live.serverList(), name) {
		return false, nil
	}
	if err := config.SaveServerEntrySetting(
		filepath.Join(w.roots.config, "config.yaml"), name, "launch-profile", profile); err != nil {
		return false, err
	}
	w.refreshBaseline()
	return true, nil
}

// bindServer is the same resolution as the switch, ending in a CONSTRUCTION rather than a move. It
// is the only way out of the pre-bound state, and it answers with what a switch answers so the
// display adopts a first binding exactly as it adopts a move — the endpoint now on the wire, the
// entry's name as the alias, and the window in force on the server just bound. The binder refuses a
// second construction, so an already-bound session is told to use `/server` instead of quietly
// growing a second engine.
func (w *rootWiring) bindServer(name string) (tui.ServerSwitchResult, error) {
	entry, err := findServer(w.live.choices(w.opts), name)
	if err != nil {
		return tui.ServerSwitchResult{}, err
	}
	if err := w.binder.bind(entry); err != nil {
		return tui.ServerSwitchResult{}, err
	}
	// The same install as the switch above, for the same reason: this is the other way a session
	// arrives ON an entry, so a pre-bound start that binds the launcher-fronted server has the
	// integration from that moment. A refused bind installs nothing.
	w.launcherPath.follow(entry)
	// And the same latch, for the switch's reason (liveSettings.followEntry): the binder has already
	// handed the engine this entry's window, and without the latch the FIRST beat's rebind would
	// re-resolve from the top-level key alone and bind that server's observation over the number its
	// entry pinned. It follows the bind, so a refused construction latches nothing.
	w.live.followEntry(entry)
	return tui.ServerSwitchResult{
		Endpoint:      entry.Endpoint,
		HostAlias:     entry.Name,
		ContextWindow: w.live.window(),
	}, nil
}
