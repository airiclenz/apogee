package tui

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/format"
	"github.com/airiclenz/apogee/internal/heartbeat"
)

// ----------------------------------------------------------------------------
// The shared single-select picker overlay (/model, /server, /schedule)
// ----------------------------------------------------------------------------
//
// The /sessions browser's simpler sibling: a modal list with one highlight, ⏎ to take the
// highlighted row, esc to close, painted through the shared popup module (renderPopup) so it shares
// the browser's chrome and right edge. It answers ONE question — which of the things the session
// could be pointed at should it be pointed at now — so the state is four plain values and the
// verbs differ only by a [pickerKind].
//
// Rows are DERIVED at render time from the state they describe, never captured at open. That is
// what lets a beat landing under an open /model picker refresh the offering in place (the
// selection is clamped, [listCursor.clampSelection]) instead of leaving the human
// choosing from a list the server has moved on from.
//
// The accept path is deliberately not a third way to bind: a picked model becomes a
// [rebindIntent] fed to [Model.applyRebind] — the very orchestration a heartbeat-observed change
// takes — so the seam call, the fail-once note, the restated start-up box and the notices all come
// from the one existing path (ADR 0024's "cold start, late seed and mid-session switch are ONE code
// path", extended to the switch the human asks for). The pick is also recorded as the last
// OBSERVATION, exactly as [Model.observeBinding] records one, so the next beat reporting the picked
// model measures as "nothing new" rather than as a fresh change to bind back.
//
// /server is the same overlay over a different question, and its accept is the same shape one level
// up: the binary moves the whole Upstream behind the unchanged seams ([ServerHost.Switch]) and
// the TUI folds what came back ([Model.foldServerSwitch]) — a fresh heartbeat generation, no model
// bound, and the new server's very first beat completing the move through that same rebind path.
//
// /model has a SECOND offering, and on a host where llama-launcher is configured it is the only one:
// the Launch profiles the launcher defines (ADR 0029 D3). "Switch model" is one question, not two —
// on the single-model local server this integration exists for, what the server advertises is a
// one-row view of the same world the profiles describe — so the verb asks it once and the wiring
// decides which half of the world can answer. That form's accept is the one that does not finish on
// the Update loop: activating a Launch profile blocks for as long as a server takes to come up, so it
// hands off to the actuation latch (actuation.go) and the completion fold there ends in one of the
// two shapes above. Its rows are also the one offering read at open rather than derived per frame,
// because they live in the launcher's config file rather than in Model state.
//
// /schedule brings three kinds more, and they are the overlay's first that answer a question
// instead of re-pointing the session (ADR 0033): a cycle picker and a mode picker, asked in that
// order for a "/schedule <prompt>" with no cycle token, and a stop picker over the live Schedules.
// The two-question flow is what the picker's [scheduleDraft] exists for — the prompt and the chosen
// cycle ride the overlay's own state to the accept that finally creates the Schedule — and the stop
// picker's rows are derived per frame like /model's, so a Schedule that fired, finished or was
// stopped under the open pane moves with it. Their verbs and their wording live in schedule.go;
// what lives here is only what every kind shares.
//
// /effort brings one more of that answering shape (ADR 0060): the levels the bound model's own
// thinking-effort dial offers, with an "auto" row under them, and an accept that layers (or drops)
// this session's override and states the resolution. It re-points the session at nothing — the dial
// is a property of the binding the session already has — so it takes pickerCycle's "⏎ choose"
// legend, and its rows are derived per frame like /model's, because the beat that lands under the
// open pane is exactly what could change which levels this model reports.
//
// Whichever offering /model lists, what the session is already on is NOT in it: a row that switches
// nothing is not a choice, and pickerHint's "⏎ switch" would be a promise it could not keep. /server
// keeps its "· current" row instead, because where the session IS is half of what a server list is
// read for.

// pickerKind names WHICH offering an open picker is listing. It is an enum rather than a callback
// field on the state so the Model keeps holding plain values only (ADR 0011) — every kind-specific
// answer (the title, the legend, the rows, the accept) is one table row away, in the package-level
// [pickerOfferings]; the Model holds the kind and nothing that could point at a function.
type pickerKind int

const (
	pickerModel              pickerKind = iota // the models the Upstream advertises — /model without a launcher
	pickerServer                               // the servers config.yaml names — /server, over m.opts.Server
	pickerLoad                                 // the Launch profiles the launcher defines — /model with one
	pickerCycle                                // how often a new Schedule fires — /schedule's first popup
	pickerScheduleMode                         // the mode that Schedule's Firings run in — /schedule's second
	pickerScheduleStop                         // the live Schedules — /schedule-stop with more than one
	pickerKeyMigration                         // what to do about one entry's plaintext key — the start-up offer
	pickerEffort                               // the levels the bound model's thinking-effort dial offers — /effort
	pickerSubAgentsServer                      // the servers a delegation may run on — /sub-agents-server
	pickerSubAgentsMigration                   // what to do about a retired sub-agents: flag — the start-up offer
	pickerMode                                 // the autonomy rungs this session may run at — the footer's mode marker
	pickerFork                                 // the prompts this session may be forked at — /fork
	pickerWorkflowBoundary                     // stop or keep the running workflows — /clear, a switch, /fork
	pickerAdoption                             // adopt, defer or reject one proposed project rule — adoption.go
	pickerGitActions                           // fetch, pull, push, sync, switch, rebase — /git and the footer's git segment
	pickerGitBranch                            // the local branches a switch may check out — the git actions' switch branch
	pickerGitRebase                            // rebase or cancel, latched — the git actions' rebase onto upstream
)

// picker is the overlay's inline state on the Model. Its zero value is "closed", so it lives inline
// in the value-copied Model like sessionBrowser and autocompleteState (ADR 0011).
type picker struct {
	open bool
	kind pickerKind
	// listSurface is the highlight and the filter — the state a list overlay that FILTERS keeps, and
	// the key contract that goes with it (listsurface.go, ADR 0053), embedded rather than re-declared
	// so `m.picker.selected` and `m.picker.filter` still read as the pane's own while there is one
	// answer to what ↑/↓, a typed letter and esc do inside a modal list. The lists that do not filter
	// hold the [listCursor] inside it and answer the same arrows through the same code.
	//
	// selected indexes the FILTERED rows the current kind derives; it is clamped rather than trusted,
	// because the list underneath it can change while the overlay is open.
	listSurface
	// profiles are the Launch-profile rows, and the one offering that is NOT derived at render time.
	// The other two describe Model state (the advertised models, the configured servers) and so can be
	// re-read every frame; a Launch profile lives in the launcher's config FILE, behind a seam that
	// re-reads it from disk (ADR 0029 D4). Reading once per open is what makes those rows fresh —
	// a profile added in the launcher's own TUI a moment ago is offered here — without turning a
	// keypress into a file read. A plain slice of plain values, safe in the copied Model.
	profiles []LaunchProfileChoice
	// draft is the half-built Schedule /schedule's two popups carry between them: the prompt the
	// human typed, and the cycle the first popup took. It is what makes a two-question flow one
	// state — plain values only, so the copied Model stays copyable (ADR 0011) — and it is cleared
	// with the rest of the overlay when the second popup accepts or esc closes either one.
	draft scheduleDraft
	// migration is what is left of a round of start-up key-migration offers (keymigration.go): the
	// `servers:` entries still to be asked about, the one being asked about now at the front. It
	// lives on the overlay so the round is one piece of state — a plain slice of plain strings, safe
	// in the copied Model (ADR 0011) — and so the whole-struct zeroing every close and accept
	// already does ends the round: esc leaves every remaining entry unasked, which is a "not now"
	// and persists nothing.
	migration []string
	// boundary is the session boundary the stop-or-keep confirm holds until it is answered
	// (pickerWorkflowBoundary, commandrun.go): which one — /clear, a /sessions switch, a /fork — and
	// what it needs to go ahead. Plain values, like migration.
	boundary pendingBoundary
	// adoption is what is left of a round of adoption offers (adoption.go): the Project config's
	// proposals still to be asked about, the one being asked about now at the front — migration's
	// shape, so the same whole-struct zeroing ends the round and esc leaves every remaining entry
	// proposed.
	adoption []domain.Proposal
	// branches are the branch picker's rows (pickerGitBranch, gitactions.go): the local branch
	// names the listing landed, read once per open like profiles because the listing is a git
	// process run off the loop. A plain slice of plain strings, safe in the copied Model (ADR 0011).
	branches []string
	// latched marks a pane whose ⏎ and second click ANSWER a question the human has to have read —
	// set only by an opener that goes through [Model.openDecisionLatch] (raiseAdoption, adoption.go;
	// raiseKeyMigration and openSubAgentsMigration, keymigration.go; raiseGitRebaseConfirm,
	// gitactions.go). Every other kind leaves it false and stays armed from the moment it opens.
	latched bool
	// latch is a latched pane's arming state, the approval pane's [decisionLatch] on the overlay: it
	// rides here so the whole-struct zeroing every close and accept already does forgets it, and no
	// dead pane leaves its keys armed for the next one.
	latch decisionLatch
}

// isArmed reports whether the pane's deciding gestures — ⏎ and the second click on a row — answer
// yet: always on a pane nobody latched, and on a latched one only once its drain marker (or the
// backstop) has armed it. The highlight, the filter, the wheel and esc are outside it.
func (p picker) isArmed() bool {
	return !p.latched || p.latch.approvalArmed
}

// maxPickerRows caps how many rows the overlay shows at once; a longer list scrolls a window around
// the selection (popupRowWindow), the maxSessionRows posture, so the pane never crowds the
// transcript off a short terminal.
const maxPickerRows = 8

// pickerHint is the one-line key legend shown at the foot of the overlay, for the three kinds that
// MOVE this session (/model, /server) and for the branch picker, which moves the workspace — "switch"
// is the honest verb only where accepting a row re-points the session or its workspace at something
// else.
//
// Every variant on a kind that filters LEADS with "type to filter", because that is the one key
// nobody can guess: there is no activation key to name (pickerKey — any printable key types) and
// letters announce themselves nowhere else the way "↑/↓" and "esc" do. What follows the segment is
// what differs by kind. The kinds that ask rather than list (pickerOffering.filters) have no filter,
// so their legends — keyMigrationHint, boundaryConfirmHint — carry no such segment.
//
// These are the EMPTY-filter legends. Once text is typed the segment gives way to "⌫ trim", and at
// zero matches only the trim and the esc entry stay — composed from these by the surface
// (filterLegend, listsurface.go), never spelt per kind.
const pickerHint = "type to filter · ↑/↓ select · ⏎ switch · esc close"

// pickerChooseHint and pickerStopHint are the legends for the kinds whose ⏎ answers a question
// rather than moving the session: "choose" where a row is an answer (/schedule's two popups, /effort,
// /sub-agents-server, the mode marker, the git actions), "stop" where it ends something (/schedule-stop). The key
// migration offers, the adoption pane and the rebase confirm carry their own (keyMigrationHint) and /fork its "⏎ fork" (forkPickerHint) — four
// verbs, because a legend that promised a switch would be wrong on every kind that is not one.
const (
	pickerChooseHint = "type to filter · ↑/↓ select · ⏎ choose · esc close"
	pickerStopHint   = "type to filter · ↑/↓ select · ⏎ stop · esc close"
)

// view is the picker's filtered view of rows: the shared surface's (listSurface.view) over the open
// kind's matched text (pickerOffering.matched), so the painter, the count and the accept all prune by
// the same cells without any of them naming which.
func (p picker) view(rows []popupRow) pickerView {
	return p.listSurface.view(rows, pickerOfferings[p.kind].matched)
}

// pickerHintFor names what ⏎ does on the open kind — the legend its [pickerOfferings] row states.
func pickerHintFor(k pickerKind) string {
	return pickerOfferings[k].hint
}

// pickerOffering is everything one [pickerKind] answers for itself: the pane's title, its key
// legend, the FULL row list before the filter prunes it, which of a row's cells the filter reads,
// and what ⏎ on a row does. rows and accept
// take the Model rather than closing over it because the rows are DERIVED per frame from the state
// they describe (the file's opening note), and accept takes the index into that OFFERING — the
// highlight indexes the filtered rows and is mapped back before it gets here (acceptPicker) — so a
// kind whose list is asked per draw re-reads it by that index at accept time rather than trusting
// the frame that drew it.
type pickerOffering struct {
	title func(Model) string
	hint  string
	rows  func(Model) []popupRow
	// matched is the kind's matched text (matchedText, listsurface.go): the cells that say what a row
	// IS — the id, the name, a label and its gloss, the prompt — and never the window, the marks or
	// the measured summary painted beside them.
	matched matchedText
	accept  func(Model, int) (tea.Model, tea.Cmd)
	// filters says whether the kind has a List filter at all. A kind that LISTS — models, servers,
	// profiles, schedules, effort levels, modes, fork points — filters; a kind that ASKS — the
	// workflow-boundary confirm, the two migration offers, the adoption pane — does not (ADR 0053,
	// 2026-10-14 amendment): its two or three answers are all on screen, so a letter typed into it
	// prunes nothing worth pruning and can only hide an answer. Its keys are the cursor's contract
	// alone (pickerKey), and its legend carries no "type to filter".
	filters bool
	// noun is what one of the kind's rows IS, in the singular — the word the zero-match row says
	// ("no model matches "zzz"", listZeroMatchNote). Only a kind that filters has one.
	noun string
	// body is what a kind that ASKS shows between its title and its rows — the adoption pane's
	// pinned fields (adoptionbody.go) — composed per frame at the pane's width. nil, and a func that
	// answers "", draw none.
	body func(Model) string
	// bodyFaintTail is how many of the body's closing lines are painted faint — the adoption pane's
	// unpinned disclosure (listContent.bodyFaintTail). nil paints none.
	bodyFaintTail func(Model) int
	// answers says the rows are the answers to the question the body asks (listContent.answers):
	// they wrap whole rather than elide, and the body gives up its lines before any of them does —
	// on a window too short for them wrapped, their glosses are cut before a label leaves it.
	answers bool
}

// fixedTitle is the title func of a kind whose pane is named by a constant — most of them; the
// model picker names its host, the two migration offers their entry and the adoption pane its rule,
// so those derive theirs from the Model.
func fixedTitle(title string) func(Model) string {
	return func(Model) string { return title }
}

// pickerOfferings is the one table every kind-specific question is answered from — pickerTitle,
// pickerHintFor, pickerOfferingRows and acceptPicker are each a lookup into it. It is package-level
// and keyed by the enum precisely so that no function value ever sits on the Model (ADR 0011); every
// value of [pickerKind] has a row here (TestEveryPickerKindHasAnOffering pins it), so the lookups
// need no missing-key branch.
//
// It is filled in by init rather than by its declaration for settingsSteps' reason (settings.go): the
// rows name Model methods that reach the painter (startProfileLoad → layout → renderPicker), and the
// painter reads the table (pickerListContent → pickerHintFor) — a reference loop the compiler refuses
// as an initialization cycle for a variable's initializer and permits for an init function, which
// runs after every declaration has been initialized. The table is written once, here, and never
// again.
var pickerOfferings map[pickerKind]pickerOffering

func init() {
	pickerOfferings = map[pickerKind]pickerOffering{
		pickerModel: {
			title:   func(m Model) string { return "switch model — " + hostDisplay(m.opts) },
			hint:    pickerHint,
			rows:    Model.modelRows,
			matched: matchLeadCell,
			filters: true,
			noun:    "model",
			accept: func(m Model, offered int) (tea.Model, tea.Cmd) {
				return m.bindPickedModel(m.offeredModels()[offered])
			},
		},
		pickerServer: {
			title:   fixedTitle("switch server"),
			hint:    pickerHint,
			rows:    Model.serverRows,
			matched: matchLeadCell,
			filters: true,
			noun:    "server",
			accept: func(m Model, offered int) (tea.Model, tea.Cmd) {
				// The one kind whose list is asked per draw (ServerHost.List): the rows are re-read here
				// rather than trusted from the frame that drew them, so a `servers:` block that shrank under
				// the open overlay costs the accept and not the process.
				servers := m.servers()
				if offered >= len(servers) {
					return m, nil
				}
				return m.switchToServer(servers[offered])
			},
		},
		pickerLoad: {
			title:   fixedTitle(loadPickerTitle),
			hint:    pickerHint,
			rows:    Model.launchProfileRows,
			matched: matchLabelAndGloss,
			filters: true,
			noun:    "profile",
			accept: func(m Model, offered int) (tea.Model, tea.Cmd) {
				return m.startProfileLoad(m.picker.profiles[offered].Name)
			},
		},
		pickerCycle: {
			title:   fixedTitle("schedule — how often"),
			hint:    pickerChooseHint,
			rows:    func(Model) []popupRow { return cycleRows() },
			matched: matchLabelAndGloss,
			filters: true,
			noun:    "cycle",
			accept: func(m Model, offered int) (tea.Model, tea.Cmd) {
				return m.acceptCycle(scheduleCycles[offered])
			},
		},
		pickerScheduleMode: {
			title:   fixedTitle("schedule — autonomy mode"),
			hint:    pickerChooseHint,
			rows:    func(m Model) []popupRow { return scheduleModeRows(m.opts.ScheduleAutoBlocked) },
			matched: matchLabelAndGloss,
			filters: true,
			noun:    "mode",
			accept: func(m Model, offered int) (tea.Model, tea.Cmd) {
				return m.acceptScheduleMode(scheduleModes[offered])
			},
		},
		pickerScheduleStop: {
			title:   fixedTitle("stop a schedule"),
			hint:    pickerStopHint,
			rows:    func(m Model) []popupRow { return scheduleStopRows(m.liveSchedules()) },
			matched: matchLabelAndGloss,
			filters: true,
			noun:    "schedule",
			accept:  Model.acceptScheduleStop,
		},
		pickerKeyMigration: {
			title:   Model.keyMigrationTitle,
			hint:    keyMigrationHint,
			rows:    func(m Model) []popupRow { return keyMigrationRows(m.opts.KeyMigration.StoreName) },
			matched: matchLabelAndGloss,
			accept:  Model.acceptKeyMigration,
		},
		pickerEffort: {
			title:   fixedTitle("thinking effort — how hard the model thinks"),
			hint:    pickerChooseHint,
			rows:    func(m Model) []popupRow { return effortRows(m.effortSupport()) },
			matched: matchLabelAndGloss,
			filters: true,
			noun:    "level",
			accept:  Model.acceptEffort,
		},
		pickerSubAgentsServer: {
			title:   fixedTitle(subAgentsServerTitle),
			hint:    pickerChooseHint,
			rows:    Model.subAgentsServerRows,
			matched: matchLeadCell,
			filters: true,
			noun:    "server",
			accept: func(m Model, offered int) (tea.Model, tea.Cmd) {
				// Re-read for pickerServer's reason and with the same answer: the targets are asked per
				// draw, so a `servers:` block that shrank under the open overlay costs the accept and nothing
				// more. The mapping past the last target is the effort picker's — absence, not an entry: the
				// one row the offering appends is `auto`, which resolves to the empty name, and anything
				// beyond it names no row at all and moves nothing.
				targets := m.subAgentsTargets()
				if offered < 0 || offered > len(targets) {
					return m, nil
				}
				name := ""
				if offered < len(targets) {
					name = targets[offered].Name
				}
				return m.retargetSubAgents(name)
			},
		},
		pickerSubAgentsMigration: {
			title:   Model.subAgentsMigrationTitle,
			hint:    keyMigrationHint,
			rows:    func(m Model) []popupRow { return subAgentsMigrationRows(m.opts.SubAgentsMigration) },
			matched: matchLabelAndGloss,
			accept:  Model.acceptSubAgentsMigration,
		},
		pickerMode: {
			title:   fixedTitle(modePickerTitle),
			hint:    pickerChooseHint,
			rows:    func(m Model) []popupRow { return modeRows(m.th) },
			matched: matchLabelAndGloss,
			filters: true,
			noun:    "mode",
			accept:  Model.acceptMode,
		},
		pickerFork: {
			title:   fixedTitle(forkPickerTitle),
			hint:    forkPickerHint,
			rows:    func(m Model) []popupRow { return forkRows(m.transcript.forkPoints()) },
			matched: matchCells(1), // the prompt's text, never its ordinal
			filters: true,
			noun:    "prompt",
			accept:  Model.acceptFork,
		},
		pickerWorkflowBoundary: {
			title:   fixedTitle(boundaryConfirmTitle),
			hint:    boundaryConfirmHint,
			rows:    func(Model) []popupRow { return boundaryRows() },
			matched: matchLabelAndGloss,
			accept:  Model.acceptBoundaryRow,
		},
		pickerAdoption: {
			title:   Model.adoptionTitle,
			hint:    keyMigrationHint,
			rows:    Model.adoptionOfferingRows,
			matched: matchLabelAndGloss,
			accept:  Model.acceptAdoption,
			body:    Model.adoptionBody,
			answers: true,
			// The disclosure closing the body is painted faint after the wrap.
			bodyFaintTail: Model.adoptionBodyFaintTail,
		},
		pickerGitActions: {
			title:   Model.gitActionsPickerTitle,
			hint:    pickerChooseHint,
			rows:    Model.gitActionRows,
			matched: matchLabelAndGloss,
			filters: true,
			noun:    "action",
			accept:  Model.acceptGitAction,
		},
		pickerGitBranch: {
			title:   Model.gitBranchPickerTitle,
			hint:    pickerHint,
			rows:    Model.gitBranchRows,
			matched: matchLeadCell,
			filters: true,
			noun:    "branch",
			accept:  Model.acceptGitBranch,
		},
		pickerGitRebase: {
			title:   Model.gitRebasePickerTitle,
			hint:    keyMigrationHint,
			rows:    Model.gitRebaseRows,
			matched: matchLabelAndGloss,
			accept:  Model.acceptGitRebase,
		},
	}
}

// currentRowCell marks the server row the session is already on. It is plain text, not styling:
// the popup module takes rows escape-stripped and styles them whole (faint, or the highlight bar on
// the selection), so a per-fragment style could not survive its truncation. It is a CELL of its own
// in /server's column schema rather than a suffix on the endpoint, so the "·" of every marked row
// lands in one column; the space that used to separate it is the popup module's gutter now.
//
// It is /server's alone. /model does not mark what the session is bound to — it does not OFFER it
// (offeredModels, offerableProfiles), because a row that switches nothing is not a choice; a server
// list is read to see where the session is as much as to move it, so there the mark stays.
const currentRowCell = "· current"

// modelUsage and serverUsage are the one-line grammars a mistyped verb earns, so surplus arguments
// teach the two working forms instead of vanishing (the confineUsage posture). /model names both of
// the things its one argument can be, because which one it takes is decided by whether this host has
// a launcher rather than by anything the human typed.
const (
	modelUsage  = "usage: /model [profile|model-id]"
	serverUsage = "usage: /server [name]"
)

// noServersNote is the one line /server owes when there is nowhere to switch to. An empty list and
// an unwired seam are deliberately worded the same: they are one situation for the human — this
// build was started without alternatives — and two sentences would only invite them to drift.
const noServersNote = "no servers configured — add a servers: block to config.yaml"

// runModelCommand drives the /model verb — the one "serve me something else" verb — in both its
// forms and over both its offerings. Which offering answers is decided ONCE, here, by whether a
// launcher host is wired: with a launcher, the Launch profiles it defines are what this host can
// be made to serve, and that supersedes the advertised list rather than sitting beside it (the
// owner's decision, 2026-07-29 — the two lists describe the same world, and a verb per list made the
// smaller one the default answer). Without a launcher, what the server already advertises is all
// there is, and a multi-model or remote server keeps exactly the picker it had.
//
// Surplus arguments are refused before either branch: the grammar belongs to the verb, not to the
// offering behind it.
//
// Idle-only either way: the advertised form drives the heartbeat's own rebind path, and the profile
// form hands a BLOCKING launcher verb to the actuation latch, which the beat after it completes
// (actuation.go, ADR 0029).
func (m Model) runModelCommand(args []string) (tea.Model, tea.Cmd) {
	if len(args) > 1 {
		return m.pickerNote(modelUsage)
	}
	if m.opts.Launcher != nil {
		return m.pickLaunchProfile(args)
	}
	return m.pickAdvertisedModel(args)
}

// modelSwitchBusyNote answers a click on the footer's model while a hold takes the Agent (a running
// Turn, a git action, a /bg launch) or a decision is pending: the switch is idle-only, and a click
// queues nothing the way a typed /model does.
const modelSwitchBusyNote = "switching model waits until apogee is idle"

// openModelPicker is the footer model click's opener ([Model.handleFooterModelClick]): what bare
// /model opens ([Model.runModelCommand]), behind the gates a typed /model meets on its way there. A
// watch refuses with the flash every refused act raises ([Model.watchRefusal]); while a hold takes
// the Agent or a decision is pending it notes that the switch waits ([modelSwitchBusyNote]); with a
// profile load in flight it names the load ([Model.actuationBlockNote]). Anything else is bare
// /model's own answer — a picker, or the note /model prints instead.
func (m Model) openModelPicker() (Model, tea.Cmd) {
	if flash, refused := m.watchRefusal(); refused {
		cmd := m.showFlash(flash)
		return m, cmd
	}
	if m.state.decisionPending() || !m.commandRunnable(parsedInput{kind: kindCommand, command: "model"}) {
		m.transcript.addNote(modelSwitchBusyNote)
		return m, nil
	}
	if m.actuation.inFlight {
		m.transcript.addNote(m.actuationBlockNote())
		return m, nil
	}
	next, cmd := m.runModelCommand(nil)
	return next.(Model), cmd
}

// pickAdvertisedModel is /model over what the server itself says it serves — the offering on every
// host without a launcher. Bare, it opens the picker; with one argument it takes that model id
// directly.
//
// The degrade ladder is asked FIRST and for both forms, because it is about whether this session can
// switch models at all — an argument form that reached the accept path with no rebind seam would
// move nothing and say nothing, which is the one outcome a command must never have.
func (m Model) pickAdvertisedModel(args []string) (tea.Model, tea.Cmd) {
	if note, blocked := m.modelSwitchBlocked(); blocked {
		// A refusal here is mostly the server's — gone, or not advertising yet — so it also asks the
		// server again now (requestBeat: single-flight, and nothing at all when unwired). The refusal
		// stands: the pick is not re-run when the answer comes.
		beat := m.requestBeat()
		next, noted := m.pickerNote(note)
		return next, tea.Batch(noted, beat)
	}
	if len(args) == 1 {
		// Matched against the WHOLE offering rather than the offered rows: the human named a model
		// instead of picking one, and "already bound to it" is a truer answer than calling it unknown.
		for _, offered := range m.hb.models {
			if offered.ID == args[0] {
				return m.bindPickedModel(offered)
			}
		}
		return m.pickerNote(fmt.Sprintf(
			"unknown model %q — /model with no argument lists what the server serves", args[0]))
	}
	if len(m.offeredModels()) == 0 {
		return m.pickerNote(noOtherModelNote)
	}
	m.picker = picker{open: true, kind: pickerModel}
	return m, nil
}

// noOtherModelNote is what a server serving exactly what the session is bound to earns: the rung
// below modelSwitchBlocked's "nothing advertised yet", reached once the current binding is excluded
// from the offering. A note and no overlay, like every other degrade — an empty pane would say less.
const noOtherModelNote = "the server serves no other model"

// offeredModels is what the model picker lists: everything the server advertises EXCEPT the model
// this session is already bound to. Switching to the model you are on is not a choice, and offering
// it is what made the overlay a one-row menu on a single-model server.
//
// It is DERIVED, like the rows themselves, so a beat landing under an open picker moves the
// exclusion with the offering — a server that starts advertising a second model grows a row, and one
// that rebinds under the session loses the row it just became.
func (m Model) offeredModels() []heartbeat.ModelSummary {
	offered := make([]heartbeat.ModelSummary, 0, len(m.hb.models))
	for _, model := range m.hb.models {
		if model.ID == m.opts.Model {
			continue
		}
		offered = append(offered, model)
	}
	return offered
}

// modelSwitchBlocked reports the honest line the ADVERTISED offering owes when there is nothing to
// pick from, in the order the reasons stack: no monitor at all, a server that is not answering or
// still loading its model, a
// display-frozen heartbeat (no rebind seam), and a server that has answered but advertised nothing.
// Each is a note and no overlay — an empty pane would be a worse answer than the sentence explaining
// it. It is the launcher-less branch's ladder alone: every rung is about what this server has told
// us, and a Launch profile is read from a config file rather than observed (pickLaunchProfile).
func (m Model) modelSwitchBlocked() (string, bool) {
	switch {
	case !m.observesUpstream():
		return "/model needs the upstream monitor — not wired", true
	case m.hb.isNotServing():
		// The offline facts are already worded once (the endpoint, and why the last beat failed), and
		// so are the loading ones; saying them a second way here would only invite the two to drift.
		return m.upstreamBlockNote(), true
	case !m.appliesRebinds():
		return "model switching is unavailable — the display is read-only", true
	case len(m.hb.models) == 0:
		return "the server has not advertised any models yet", true
	}
	return "", false
}

// runServerCommand drives the /server verb in both its forms: bare, it opens the picker over the
// servers the binary assembled; with one argument it takes that server by name. Surplus arguments
// are a usage note.
//
// The degrade is asked first and for both forms, exactly as /model's ladder is and for the same
// reason: an argument form reaching the accept path with no switch seam would move nothing and say
// nothing. Unlike /model it consults neither the heartbeat nor the offline state — where the session
// can go is config, not an observation, and a server switch is the one useful thing to do WHILE the
// current server is unreachable.
//
// Synchronous and idle-only like /model: the seam it drives mutates the engine and constructs a
// client, which Agent.SwitchUpstream allows only at a boundary.
func (m Model) runServerCommand(args []string) (tea.Model, tea.Cmd) {
	if len(args) > 1 {
		return m.pickerNote(serverUsage)
	}
	servers := m.servers()
	if !m.serverActs().CanSwitch || len(servers) == 0 {
		return m.pickerNote(noServersNote)
	}
	if len(args) == 1 {
		if choice, ok := serverNamed(servers, args[0]); ok {
			return m.switchToServer(choice)
		}
		return m.pickerNote(fmt.Sprintf(
			"unknown server %q — configured: %s", args[0], serverNameList(servers)))
	}
	m.picker = picker{open: true, kind: pickerServer,
		listSurface: listSurface{listCursor: listCursor{selected: m.currentServerRow()}}}
	return m, nil
}

// servers is the switchable Upstreams as they stand RIGHT NOW ([ServerHost.List], asked per draw):
// the one read every surface that offers a server goes through, so the picker, the pre-bound ask and the
// settings pane's popup all offer what the `servers:` block says at the moment they are drawn rather
// than what it said at launch. An unwired provider is an empty list — the nil-seam degrade every
// other seam takes.
func (m Model) servers() []ServerChoice {
	if m.opts.Server == nil {
		return nil
	}
	return m.opts.Server.List()
}

// serverActs is what the Upstream host says it can do ([ServerHost.Acts]), with the unwired host
// answering for a nil one: the zero [ServerActs] is "none of it", so every gate reads one flag
// instead of a nil check and a call.
func (m Model) serverActs() ServerActs {
	if m.opts.Server == nil {
		return ServerActs{}
	}
	return m.opts.Server.Acts()
}

// serverNamed is the choice called name, and whether the list still holds one — the resolution both
// "/server <name>" and the settings pane's popup make before anything is asked to move, so a name
// that left the list between the offer and the accept is answered rather than acted on.
func serverNamed(servers []ServerChoice, name string) (ServerChoice, bool) {
	for _, choice := range servers {
		if choice.Name == name {
			return choice, true
		}
	}
	return ServerChoice{}, false
}

// currentServerRow is the row the server picker opens on: the one this session is on, identified by
// NAME — the same comparison the "· current" mark is drawn by. The name IS the entry's identity in
// the binary's `servers:` list (ADR 0036 decision 1), and [Options.HostAlias] is exactly the bound
// entry's name on every start shape, so two entries that share one endpoint are told apart here
// rather than conflated onto whichever of them the list happens to hold first.
func (m Model) currentServerRow() int {
	for i, choice := range m.servers() {
		if choice.Name == m.opts.HostAlias {
			return i
		}
	}
	return 0
}

// serverNameList names the switchable servers for the unknown-argument note, in the order the
// picker lists them.
func serverNameList(servers []ServerChoice) string {
	names := make([]string, 0, len(servers))
	for _, choice := range servers {
		names = append(names, choice.Name)
	}
	return strings.Join(names, ", ")
}

// switchToServer is the accept path both forms of /server share — a highlighted row and
// "/server <name>". It closes the overlay, asks the binary to move the session
// ([ServerHost.Switch], synchronously on the Update loop: it mutates the engine and constructs a
// client, and opens no connection of its own), and folds what came back.
//
// The seam is validate-then-commit all the way down, so an error means nothing moved and the note
// is the whole of the answer. A success is already true by the time it returns, which is why
// [Model.foldServerSwitch] can state it rather than attempt it.
//
// Choosing the server the session is already on is answered rather than ignored, the already-bound
// posture: an explicit act deserves a reply, and re-switching would tear down a live binding to
// arrive back where it started. It is still a CHOICE, though, so it is offered to the recording seam
// on the same terms a move is: naming where you already are is the only way to pin the server
// start-up put you on, and refusing to record it would leave that human no route to the key at all.
// "Already on" is a question about the ENTRY, not about the URL: a sibling entry pointing at the
// same endpoint is a different entry — its own key source and its own recorded pin — so picking it
// is a real switch, and the rebinding it costs is the whole point of having asked for it.
//
// A PRE-BOUND session takes the same accept one step lower down (ADR 0036 decision 3): there is no
// engine to move, so the choice CONSTRUCTS one ([Model.bindToServer], prebound.go). The branch is
// here rather than in the two callers so both forms of the verb — the highlighted row and
// "/server <name>" — reach it, and neither can be the one that still tries to switch.
func (m Model) switchToServer(choice ServerChoice) (tea.Model, tea.Cmd) {
	m.picker = picker{}
	if m.prebound() {
		return m.bindToServer(choice)
	}
	if choice.Name == m.opts.HostAlias {
		m.transcript.addNote("already on " + choice.Name + " (" + choice.Endpoint + ")")
		// The recording is stated on a line of its own here, where the move's own note (which carries
		// it as savedChoiceClause) is not there to hang it on.
		record := recordServerChoice(m.opts.Server, choice.Name)
		if record.saved {
			m.transcript.addNote(serverSavedNote)
		}
		if w, ok := record.warn(); ok {
			m.note(kindChoiceUnrecorded, contactEvent, w)
		}
		return m, nil
	}
	from := hostDisplay(m.opts) // the label the footer used for the old server, captured before it moves
	result, err := m.opts.Server.Switch(choice.Name)
	if err != nil {
		m.transcript.addNote("could not switch server: " + err.Error())
		return m, nil
	}
	// The move is now true, so it is also the choice this human should not have to make again: the
	// name goes to the recording seam, which writes it when it belongs to a configured entry and
	// skips it silently when it does not (ADR 0036 decision 2, [ServerHost.RecordChoice]).
	return m.foldServerSwitch(from, result, recordServerChoice(m.opts.Server, choice.Name))
}

// serverSavedNote is what a RECORDED re-selection says: the `server:` key now names the entry this
// session is already on, so the next session starts here without being asked. It states as a line
// what [savedChoiceClause] states as a clause, for the one path that has no move to hang a clause on
// — the same key, named the same way, because the key is what the human will find in config.yaml.
const serverSavedNote = "server: saved — this entry starts the next session"

// ----------------------------------------------------------------------------
// /sub-agents-server — where this session's DELEGATIONS run (ADR 0045)
// ----------------------------------------------------------------------------

// subAgentsServerUsage is the note a surplus argument earns. It is /server's usage line for
// /server's grammar: one optional name, the picker as the bare form.
const subAgentsServerUsage = "usage: /sub-agents-server [name]"

// subAgentsServerTitle names what the overlay is choosing. It says SUB-AGENTS rather than "server",
// because the one thing a human must not read this pane as is the /server picker: taking a row here
// moves where the delegations go and leaves the session exactly where it is.
const subAgentsServerTitle = "sub-agents server — where delegations run"

// noSubAgentsTargetsNote is the one line the verb owes when there is nowhere to delegate to. An
// empty list and an unwired host are worded the same, for noServersNote's reason: they are one
// situation for the human — this build offers no target — and two sentences would only drift.
const noSubAgentsTargetsNote = "no servers configured — add a servers: block to config.yaml"

// subAgentsSavedClause is what a RECORDED pick adds to the line stating it: the `sub-agents-server:`
// key now names the entry this session's delegations run on, so the next session routes there
// without being asked. It names the key rather than describing it — savedChoiceClause's own reason,
// since the key is what the human will find in config.yaml.
//
// It is therefore the clause of a pick that NAMES an entry, and only that: the `auto` row records
// the ABSENCE of the key, which is the opposite write, and says so with [subAgentsClearedClause].
const subAgentsSavedClause = " · sub-agents-server: saved"

// subAgentsClearedClause is [subAgentsSavedClause]'s sibling, and the clause the `auto` row earns:
// accepting that row REMOVES the `sub-agents-server:` key rather than writing one
// ([DelegationHost.RecordChoice]), so the opt-out survives a restart. It names the same key for the
// same reason, and the two are never interchangeable — claiming "saved" for a removal would send a
// human looking in config.yaml for a line that is no longer there.
const subAgentsClearedClause = " · sub-agents-server: cleared"

// subAgentsAutoLabel is the ONE spelling of the opt-out, shared by the picker's last row and by the
// argument form, which answers to the same word. One constant because the two forms may never
// disagree about what the verb offers (runSubAgentsServerCommand): a row a human can take with ⏎
// while typing its name earns `unknown server "auto"` would be exactly that disagreement.
const subAgentsAutoLabel = "auto"

// subAgentsAutoDescription is what the `auto` row says out loud, effortRows' reason: every other row
// names a configured entry and so names itself, while the row that names none has to state what
// taking it DOES.
const subAgentsAutoDescription = "— no routing; delegations run on this session's own server"

// subAgentsAutoResolved is what the note hangs off the label once the opt-out is taken. A named pick
// states the entry and stops there; `auto` is not an entry, so the line says what it resolved to.
const subAgentsAutoResolved = " · this session's own server"

// subAgentsDescriptionSeparator joins an entry's `description:` to the endpoint it describes, in the
// same cell. It is the mid-dot the notes above hang their clauses off, so one glyph means "and also,
// about the same thing" everywhere this verb speaks.
const subAgentsDescriptionSeparator = " · "

// runSubAgentsServerCommand drives the /sub-agents-server verb in both its forms: bare, it opens the
// picker over the `servers:` entries a delegation may run on; with one argument it takes that entry
// by name. Surplus arguments are a usage note.
//
// The degrade is asked first and for both forms, /server's ladder exactly: an argument form reaching
// the accept path with no seam would move nothing and say nothing. What it asks is the DELEGATION
// host rather than the server one — a session may be perfectly able to switch its own upstream and
// still route no delegations at all (a Driver that composed no such host, ADR 0031) — and the name
// is resolved against the targets the picker would have listed, so the two forms can never disagree
// about what exists — the picker's synthetic `auto` row included, which this form takes by name.
//
// Unlike its two neighbours it runs MID-RUN (ADR 0045): it moves where the next delegation is
// spawned, touches neither this session's engine nor a sub-agent already in flight, and is wanted
// exactly while an orchestration is working.
func (m Model) runSubAgentsServerCommand(args []string) (tea.Model, tea.Cmd) {
	if len(args) > 1 {
		return m.pickerNote(subAgentsServerUsage)
	}
	targets := m.subAgentsTargets()
	if len(targets) == 0 {
		return m.pickerNote(noSubAgentsTargetsNote)
	}
	if len(args) == 1 {
		// A CONFIGURED entry answers the name FIRST, the word `auto` included: the entries are the
		// file's and the row is this pane's, so a `servers:` block that happens to carry that name
		// keeps it reachable by name in both forms. Only when no entry answers does the word mean the
		// last row — the opt-out — which is the empty name the seams read as "no routing".
		if choice, ok := serverNamed(targets, args[0]); ok {
			return m.retargetSubAgents(choice.Name)
		}
		if args[0] == subAgentsAutoLabel {
			return m.retargetSubAgents("")
		}
		return m.pickerNote(fmt.Sprintf(
			"unknown server %q — configured: %s", args[0], serverNameList(targets)))
	}
	// It opens on the FIRST row rather than on a marked one: which entry takes the delegations right
	// now is the wiring's state, not the renderer's, and a highlight guessed from the session's own
	// server would point at the wrong row on every session that routes elsewhere.
	m.picker = picker{open: true, kind: pickerSubAgentsServer}
	return m, nil
}

// subAgentsTargets is the entries a delegation may be pointed at as they stand RIGHT NOW
// ([DelegationHost.Targets], asked per draw): the one read this verb's picker, its argument form and
// its accept all go through, so what is offered, what is resolved and what is taken are one list.
// An unwired host is an empty list — the nil-seam degrade every other seam takes.
func (m Model) subAgentsTargets() []ServerChoice {
	if m.opts.Delegation == nil {
		return nil
	}
	return m.opts.Delegation.Targets()
}

// subAgentsServerRows is one row per configured entry: the name and its endpoint, the two cells
// /server's rows carry — the second of which also carries the entry's `description:` when it has
// one, since this is the pane where a human is choosing between boxes and "fast local 27B — search
// and edits" is the whole of what makes that a choice rather than a guess (ADR 0069, the same words
// the model is offered). It rides the endpoint's cell rather than a third column of its own so a
// file where nobody wrote a description draws exactly the two columns it drew before.
//
// It carries NO third marker cell, and that is deliberate — the "· current"
// mark of the server picker is drawn from [Options.HostAlias], the entry this SESSION is bound to,
// which is the one thing a delegation target is not: marking it here would tell a human their
// delegations run on the box they are talking to, on every session where they do not.
//
// The LAST row is `auto`, effortRows' shape: the row that names no entry because taking it clears
// the routing rather than pointing it somewhere, so the delegations run on the server this session
// is itself talking to. It is an ACTION and not a marker — which is why it costs the pane no third
// cell — and it is offered unconditionally, because the opt-out is exactly as available on a file
// with two entries as on one with ten.
//
// A target carrying a measured summary ([ServerChoice.Stats]) gains a third cell after that one —
// serverRows' summary column, dropping the endpoint the same way when the pane is too narrow (the
// description stays: it is the choice's reason, the endpoint only its address). With no summary on
// any target the rows are the two cells above, unchanged.
func (m Model) subAgentsServerRows() []popupRow {
	targets := m.subAgentsTargets()
	compose := func(withEndpoint bool) []popupRow {
		rows := make([]popupRow, 0, len(targets)+1)
		for _, choice := range targets {
			parts := make([]string, 0, 2) // the endpoint and the description
			if withEndpoint {
				parts = append(parts, stripEscapes(choice.Endpoint))
			}
			if described := stripEscapes(choice.Description); described != "" {
				parts = append(parts, described)
			}
			second := ""
			if len(parts) > 0 {
				second = "— " + strings.Join(parts, subAgentsDescriptionSeparator)
			}
			row := popupRow{stripEscapes(choice.Name), second}
			if summary := serverSummaryCell(choice.Stats); summary != "" {
				row = append(row, summary)
			}
			rows = append(rows, row)
		}
		return append(rows, popupRow{subAgentsAutoLabel, subAgentsAutoDescription})
	}
	return m.fitServerRows(targets, compose)
}

// fitServerRows is the narrow-width rule both server pickers share (ADR 0085): the row set compose
// builds WITH endpoints is kept when it fits the pane, and rebuilt without them when it does not
// and some row carries a measured summary — the endpoint drops first, then the painter's own
// truncation shortens the summary, and the name is never what goes. A pane with no summary on any
// row keeps its endpoints at every width, the rows it drew before summaries existed.
func (m Model) fitServerRows(choices []ServerChoice, compose func(withEndpoint bool) []popupRow) []popupRow {
	rows := compose(true)
	if !anyServerStats(choices) || popupRowsFit(m.th, rows, popupInnerWidth(m.th, m.slotWidth())) {
		return rows
	}
	return compose(false)
}

// anyServerStats reports whether some choice carries a measured summary.
func anyServerStats(choices []ServerChoice) bool {
	for _, choice := range choices {
		if choice.Stats != nil {
			return true
		}
	}
	return false
}

// popupRowsFit reports whether every row, laid out in the pane's aligned columns and led by the
// row marker, fits inner cells — the measure the painter truncates against.
func popupRowsFit(th theme, rows []popupRow, inner int) bool {
	widths := popupColumnWidths(th, rows)
	for _, row := range rows {
		if popupRowIndent+th.measure.Width(layoutPopupRow(th, row, widths)) > inner {
			return false
		}
	}
	return true
}

// serverSummaryCell is a row's measured-summary cell: "" for no summary (the column then costs
// nothing), "· no data" under the sample floor, else "· ttft 1.8s · 42 tok/s · 2/20 failed". A
// summary of the last RECORDED model rather than the bound one names it first, in parentheses, so
// the figures are never read as the bound model's.
func serverSummaryCell(s *ServerSummary) string {
	if s == nil {
		return ""
	}
	label := ""
	if s.LastRecorded && s.Model != "" {
		label = "(" + stripEscapes(s.Model) + ") "
	}
	if s.NoData {
		return "· " + label + "no data"
	}
	ttft := "ttft —"
	if s.HasTTFT {
		ttft = "ttft " + formatSummaryDuration(s.TTFT)
	}
	rate := "— tok/s"
	if s.HasTokensPerSec {
		rate = fmt.Sprintf("%.0f tok/s", s.TokensPerSec)
	}
	return fmt.Sprintf("· %s%s · %s · %d/%d failed", label, ttft, rate, s.Failed, s.Total)
}

// formatSummaryDuration reads a time-to-first-token the way a human compares two servers: whole
// milliseconds under a second, else seconds to one decimal.
func formatSummaryDuration(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	return fmt.Sprintf("%.1fs", d.Seconds())
}

// retargetSubAgents is the accept path both forms of the verb share — a highlighted row and
// "/sub-agents-server <name>", the `auto` row of each being the EMPTY name: the opt-out the seams
// read as "no routing at all", and the one name that names no entry. It closes the overlay, asks the
// host to move the routing
// ([DelegationHost.Retarget], synchronously on the Update loop like every other seam call), and folds
// what came back.
//
// The seam is validate-then-commit: an error means nothing moved and the note is the whole of the
// answer. A success states the CHOICE and nothing about routing — that the delegations now go there
// is said once, by the routing notice, when the newly named server is first observed
// ([DelegationHost.Retarget]), and a second sentence here would either duplicate it or, worse, state
// a route that is not in force yet.
//
// Naming the entry the delegations already run on is not answered specially, because nothing here
// can know it is: the live target is the wiring's, and re-pointing at it is idempotent — the same
// entry re-resolved, the same routing, one recording of a choice the human just made deliberately.
func (m Model) retargetSubAgents(name string) (tea.Model, tea.Cmd) {
	m.picker = picker{}
	if m.opts.Delegation == nil {
		// Neither caller can reach here with an unwired host — both resolve the name against the
		// targets first, and an unwired host offers none — so this is the nil-seam degrade stated
		// rather than relied on: a modal accept is the last place a renderer may panic.
		return m.pickerNote(noSubAgentsTargetsNote)
	}
	if err := m.opts.Delegation.Retarget(name); err != nil {
		m.transcript.addNote("could not retarget the sub-agents: " + stripEscapes(err.Error()))
		return m, nil
	}
	// The move is now true, so it is also the choice this human should not have to make again: the
	// name goes to the recording seam, which writes it when it belongs to a configured entry and
	// skips it silently when it does not ([DelegationHost.RecordChoice]).
	record := recordSubAgentsChoice(m.opts.Delegation, name)
	label := name
	if name == "" {
		// The opt-out names no entry, so the line says the word the row carries and what taking it
		// resolved to; there is no target to state.
		label = subAgentsAutoLabel + subAgentsAutoResolved
	}
	clause := ""
	if record.saved {
		// A write happened, and which one it was is what the clause states: the two are opposites —
		// a named entry goes UNDER the key, the empty name removes the key.
		clause = subAgentsSavedClause
		if name == "" {
			clause = subAgentsClearedClause
		}
	}
	m.transcript.addNote("sub-agents server: " + label + clause)
	if w, ok := record.warn(); ok {
		m.note(kindChoiceUnrecorded, contactEvent, w)
	}
	return m, nil
}

// recordSubAgentsChoice persists the entry this session's delegations now run on as the key the NEXT
// session starts from, through the seam the binary backs. It is [recordServerChoice] one key across,
// and it answers the same three ways: recorded, silently skipped (a name no `servers:` entry holds,
// or a host that records nothing), or failed — and a failure is a warning and nothing more, because
// the retarget already landed and stays landed.
//
// The EMPTY name is passed on rather than short-circuited: it is the `auto` row, and what the seam
// records for it is the ABSENCE of the key ([DelegationHost.RecordChoice]), which is a write like
// any other — skipping it here would leave a stale key routing the NEXT session at a target this one
// just opted out of.
func recordSubAgentsChoice(host DelegationHost, name string) choiceRecord {
	if host == nil {
		return choiceRecord{}
	}
	saved, err := host.RecordChoice(name)
	if err != nil {
		return choiceRecord{warning: "could not record the sub-agents server choice: " + stripEscapes(err.Error())}
	}
	return choiceRecord{saved: saved}
}

// ----------------------------------------------------------------------------
// /model over the Launch profiles — the launcher's offering (ADR 0029 D3)
// ----------------------------------------------------------------------------

// loadPickerTitle names the offering and whose it is. It is /model's own title with the launcher in
// place of the host, because that is the honest qualifier here: the advertised offering belongs to
// one server, while a Launch profile carries its own address — and the rows say so when that address
// differs from the session's.
const loadPickerTitle = "switch model — llama-launcher"

// runningRowCell marks a profile discovery attributes to a live instance right now — the
// currentRowCell posture (a plain-text cell of its own, because the popup module styles rows whole
// and aligns them by column), for a fact that is about the world rather than about this session: a
// running profile is not necessarily the one this session is talking to.
const runningRowCell = "· running"

// noProfilesNote is what a launcher config with nothing in it earns. It names no path, deliberately:
// where the launcher's config lives is the composition root's knowledge (ADR 0029 D1/D4), and a
// renderer that guessed a path would eventually name the wrong one.
const noProfilesNote = "no launch profiles defined — add profiles to the llama-launcher config"

// pickLaunchProfile is /model over the Launch profiles the launcher's config defines — the offering
// on a host where llama-launcher is wired. Bare, it opens the picker; with one argument it activates
// that profile by name.
//
// The rows are read at OPEN and for BOTH forms, which is the whole of ADR 0029 D4's freshness rule:
// the seam re-reads the launcher's config from disk, so a profile added seconds ago in the
// launcher's own TUI is offered here — and the argument form is checked against the same list the
// picker would have shown, so the two forms can never disagree about what exists.
//
// The ladder here is about the launcher rather than about the server, which is why it consults
// nothing the heartbeat observed — not even the offline rung: bringing a server up is the one useful
// act while the current one is down, exactly as /server's is (and what displacing a running server
// or a loaded model costs is the LAUNCHER's own config to answer, auto_stop_server and auto_unload
// included; apogee adds no policy of its own). Two things can be missing instead: the config the
// seam reads, and the profiles it was supposed to hold. Each is one sentence and no overlay.
func (m Model) pickLaunchProfile(args []string) (tea.Model, tea.Cmd) {
	profiles, err := m.opts.Launcher.Profiles()
	if errors.Is(err, ErrNoLauncher) {
		// The integration is wired but switched OFF right now — `llama-launcher: off`, or a key the
		// pane cleared mid-session (ADR 0037). That is not a failure of /model: it is the host having
		// no launcher, which is answered by the models the server itself advertises. The nil-host
		// branch above says the same thing about a machine that never wired one.
		return m.pickAdvertisedModel(args)
	}
	if err != nil {
		// The one failure that sinks the list — no config at the configured path, a config that will
		// not parse. It is the launcher's own words about a file on this machine, so it is
		// escape-stripped like every other untrusted line reaching the terminal.
		return m.pickerNote(stripEscapes(err.Error()))
	}
	if len(profiles) == 0 {
		return m.pickerNote(noProfilesNote)
	}
	if len(args) == 1 {
		// Matched against every DEFINED profile rather than the offered rows, the advertised form's
		// posture: a profile that is already loaded is still configured, and answering "unknown" for a
		// name the config plainly holds would be a lie. Re-activating it is the launcher's own
		// idempotent no-op, which says so.
		for _, choice := range profiles {
			if choice.Name == args[0] {
				return m.startProfileLoad(choice.Name)
			}
		}
		return m.pickerNote(fmt.Sprintf(
			"unknown launch profile %q — configured: %s", args[0], profileNameList(profiles)))
	}
	offered := offerableProfiles(profiles, sessionAddr(m.opts.Endpoint))
	if len(offered) == 0 {
		return m.pickerNote(onlyProfileLoadedNote)
	}
	m.picker = picker{open: true, kind: pickerLoad, profiles: offered}
	return m, nil
}

// onlyProfileLoadedNote is what a launcher whose every defined profile is the one already serving
// this session earns — the launcher-side twin of noOtherModelNote, and the rung below noProfilesNote:
// profiles exist, but none of them is somewhere else to go.
const onlyProfileLoadedNote = "the only launch profile is already loaded"

// offerableProfiles drops the Launch profile this session is ALREADY served by: one the launcher
// attributes to a live instance at the very address the session is talking to. Every other profile
// stays, running ones included — a profile running on another port is precisely the switch this verb
// exists for, and its row says where it lives (elsewherePort).
//
// Two unknowns exclude nothing, both in the same direction: a session endpoint that would not parse
// (sessionAddr's honest ""), and attribution the bridge could not make unambiguously (which reaches
// here as no profile marked running at all). An address we cannot name is no evidence that a profile
// shares it, and dropping a row on that guess would hide the very profile the human came to load.
func offerableProfiles(profiles []LaunchProfileChoice, here string) []LaunchProfileChoice {
	if here == "" {
		return profiles
	}
	offered := make([]LaunchProfileChoice, 0, len(profiles))
	for _, choice := range profiles {
		if choice.Running && choice.Addr == here {
			continue
		}
		offered = append(offered, choice)
	}
	return offered
}

// profileNameList names the defined profiles for the unknown-argument note, in the order the picker
// lists them (the launcher's own display order, favourites first).
func profileNameList(profiles []LaunchProfileChoice) string {
	names := make([]string, 0, len(profiles))
	for _, choice := range profiles {
		names = append(names, stripEscapes(choice.Name))
	}
	return strings.Join(names, ", ")
}

// launchProfileRows is one row per OFFERED Launch profile (the profile already serving this session
// is not among them — offerableProfiles): the name the human gave it in the launcher's config, which
// is also the /model argument and the footer alias afterwards, the backend it runs on, the context
// window it was configured with when it states one, the port it would serve at when that is NOT
// where this session is pointed, and the running mark.
//
// The port is shown only for a profile that lives somewhere else, because that is the moment it
// matters: loading it will move the session. A profile on the session's own server needs no address —
// it is the address the footer is already showing.
//
// Those five facts are five CELLS in a fixed schema — ["name", "— backend", "· 32k", "(:8080)",
// "· running"] — rather than one concatenated label: a tier a profile does not state is an empty
// cell, which still pads, so a nameless backend or an unstated window cannot slide the columns after
// it sideways and the pane reads as a table. Each separator leads the cell it introduces, so the
// "—", the "·" and the "(" line up down the pane too, and a tier NO offered profile states collapses
// away entirely (layoutPopupRow).
//
// EVERY cell built from the launcher's text is escape-stripped here — the name, the backend and the
// port alike. The port needs it as much as the other two: net.SplitHostPort rejects "[" and "]" but
// passes an ESC byte straight through, so an address like "1.2.3.4:\x1bc9999" would otherwise carry a
// live terminal reset into the pane, which the popup module (ANSI-preserving truncation, no strip of
// its own) would faithfully paint.
func (m Model) launchProfileRows() []popupRow {
	here := sessionAddr(m.opts.Endpoint)
	rows := make([]popupRow, 0, len(m.picker.profiles))
	for _, choice := range m.picker.profiles {
		backend, window, port, running := "", "", "", ""
		if choice.Backend != "" {
			backend = "— " + stripEscapes(choice.Backend)
		}
		if tokens := format.Tokens(choice.ContextWindow); tokens != "" {
			window = "· " + tokens
		}
		if elsewhere := elsewherePort(choice.Addr, here); elsewhere != "" {
			port = "(" + stripEscapes(elsewhere) + ")"
		}
		if choice.Running {
			running = runningRowCell
		}
		rows = append(rows, popupRow{stripEscapes(choice.Name), backend, window, port, running})
	}
	return rows
}

// sessionAddr reduces the session's endpoint URL to the host:port a Launch profile's address is
// spelled in, for the comparison the port marker is drawn by. An endpoint that will not parse
// reduces to nothing, which shows every row its port — the safe direction, since an unknown session
// address is no evidence that a profile shares it.
func sessionAddr(endpoint string) string {
	u, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil {
		return ""
	}
	return u.Host
}

// elsewherePort is the "(:8081)" a row earns when the profile would serve at an address other than
// the session's. An address the launcher could not resolve carries no marker: there is nothing
// truthful to show, and ":0" would read as a fact.
//
// What it returns is still the LAUNCHER's text and is not sanitized: net.SplitHostPort validates the
// shape of an address, not its bytes. The caller escape-strips the cell it builds from this.
func elsewherePort(addr, here string) string {
	if addr == "" || addr == here {
		return ""
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" {
		return ""
	}
	return ":" + port
}

// pickerNote is the "one honest line, no overlay" answer every /model and /server degrade takes: a
// transcript note and an unchanged session.
func (m Model) pickerNote(note string) (tea.Model, tea.Cmd) {
	m.transcript.addNote(note)
	return m, nil
}

// pickerKey routes a keypress while the picker is open (at idle, and — for /schedule's kinds, whose
// verb is live mid-run — while a worker works). Every key of it is the shared list contract
// (listKey, listsurface.go): ↑/↓ move the highlight (wrapping, the sessionBrowser posture), ⏎ takes
// the highlighted row, esc closes, and — on a kind that filters (pickerOffering.filters) — everything
// PRINTABLE types, the key's runes extending the filter that prunes the rows. A kind that asks rather
// than lists takes the cursor's contract alone (listCursor.key): a letter it does not bind and
// backspace reach no filter, because it has none. It always fully consumes the key — the picker is
// modal, so a key the surface hands back (listUnclaimed) is swallowed here rather than routed on.
//
// What is left in this file is the two acts a picker's keys MEAN: closing the overlay clears the
// half-built Schedule and the migration round with it (the whole-struct zeroing), and accepting
// resolves the highlighted row through the kind that is open (acceptPicker).
func (m Model) pickerKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if m.picker.kind == pickerWorkflowBoundary {
		// The confirm answers its own y and n ahead of the list contract, and its esc cancels the
		// boundary rather than merely closing: what the confirm held back resumes either way
		// (commandrun.go).
		if next, cmd, ok := m.boundaryKey(msg); ok {
			return next, cmd
		}
	}
	offering, rows := pickerOfferings[m.picker.kind], m.pickerOfferingRows()
	var (
		verdict listVerdict
		cmd     tea.Cmd
	)
	if offering.filters {
		verdict, cmd = m.listKey(&m.picker.listSurface, msg, rows, offering.matched, listWrapsAround)
	} else {
		// No filter ever narrows a question kind, so the rows it paints are its whole offering.
		verdict = m.picker.listCursor.key(msg, len(rows), listWrapsAround)
	}
	switch verdict {
	case listCloses:
		m.picker = picker{}
		return m, nil
	case listAccepts:
		if !m.picker.isArmed() {
			return m, nil // the latch: a ⏎ in flight when the pane opened answers nothing (openDecisionLatch)
		}
		return m.acceptPicker()
	case listSwallowed, listUnclaimed:
		// Both end the same way here: the surface either spent the key or found no use for it, and a
		// modal with no verbs of its own swallows whatever is left — a question kind's unbound letter
		// among them. A rune into the filter prunes
		// rows, and a shorter row list is a shorter pane — the repaint tail lays out again when the
		// viewport widget's height no longer matches the transcript's drawn row count (settle,
		// model.go).
	}
	return m, cmd
}

// pickerWheel walks the picker's highlight one row per notch while the pointer is over the pane —
// the keyboard's ↑/↓ under the wheel, against the FILTERED view pickerKey and the painter already
// share (pickerFilteredView, counted by pickerCount), so a notch and an arrow can never disagree
// about which row is highlighted and neither can move the human onto a row the filter has pruned
// away. handled is false anywhere else, which leaves the notch to the rest of the chain
// (foldMouseWheel, mouse.go): an overflowing prompt box under the pointer, else the transcript
// scrolling above and behind the pane.
//
// Inside the rectangle it is ALWAYS handled, whatever kind is open: the picker is modal (its claim
// in keyClaimOrder, model.go), and a notch over it must never reach the transcript behind it. No
// kind is special-cased either — the rows come from pickerOfferingRows, which already answers per
// kind — so /schedule's two-step flow and the start-up key migration walk the offering the CURRENT
// step is showing, and a notch changes nothing else about the round: the half-built Schedule and the
// entries still to be asked about are the accept's business, not the highlight's.
//
// It CLAMPS at the ends where these keys WRAP, and the clamp is the list module's own rather than
// this pane's ([listCursor.wheel], listsurface.go): ↑/↓ walk a list as a cycle, while a wheel is a
// scroll.
func (m Model) pickerWheel(msg tea.MouseWheelMsg) (Model, bool) {
	if !m.picker.open {
		// Asked before the frame is composed, because every wheel notch asks: with no pane up there is
		// nothing to place, and composing the frame's overlays to learn that would put a render on the
		// path of a notch the pane has no part in (browserWheel, sessions.go).
		return m, false
	}
	y0, h, ok := m.frameSpans().pane(panePicker)
	if !ok || msg.Y < y0 || msg.Y >= y0+h {
		return m, false
	}
	m.picker.wheel(msg, m.pickerCount())
	return m, true
}

// acceptPicker resolves ⏎ on the highlighted row through the open kind's [pickerOfferings] row. The
// highlight indexes the FILTERED rows, so it is mapped back to the offering it names
// (pickerView.offeringIndex) before any underlying list is touched: with a filter set, "the third
// painted row" and "the third model advertised" are different rows, and taking the second would move
// the session somewhere the human never saw. The caller has already established that there is a row
// to take (pickerKey) and the selection is clamped, so the mapping fails only on a list that emptied
// between the two reads.
//
// While watching, no row is taken: every kind's accept moves the engine, the session or the host
// (the mode, effort and confinement rungs, a model or server switch, a fork), and the session in
// view is someone else's — the accept is refused with watch mode's flash, and the overlay stays up
// for esc to close ([Model.watchRefusal]).
func (m Model) acceptPicker() (tea.Model, tea.Cmd) {
	if flash, refused := m.watchRefusal(); refused {
		cmd := m.showFlash(flash)
		return m, cmd
	}
	offered, ok := m.pickerFilteredView().offeringIndex(m.picker.selected)
	if !ok {
		return m, nil
	}
	return pickerOfferings[m.picker.kind].accept(m, offered)
}

// acceptMode takes the mode picker's highlighted row, named by its index into the OFFERING
// (acceptPicker resolves the filter first), and moves this session onto that rung. It does exactly
// what Shift+Tab does with the rung it lands on (model.go's "shift+tab" case): the engine seam
// first, then opts.Mode, which is what the footer renders. The pane is a second ROUTE to the ladder
// and never a second policy — every rung the chord can reach is takeable here, Auto included,
// because this is the session's own autonomy and refusing it in one route only would be a new
// restriction.
//
// The ladder is re-derived rather than trusted from the frame that drew the rows (acceptEffort's
// posture), so an index naming no rung closes the overlay and moves nothing.
func (m Model) acceptMode(offered int) (tea.Model, tea.Cmd) {
	ladder := domain.ModeLadder()
	m.picker = picker{}
	if offered < 0 || offered >= len(ladder) {
		return m, nil
	}
	mode := ladder[offered]
	m.eng.SetMode(mode)
	m.opts.Mode = mode // the footer renders the mode from opts.Mode (footerContent)
	return m, nil
}

// bindPickedModel is the accept path both forms of /model share — a highlighted row and
// "/model <id>". It takes the whole advertised entry rather than an id and a window because a pick
// is decided from what the server said about THAT model — the window it binds and the effort
// vocabulary it judges the session override against are both entry facts, and splitting them into
// parameters would invite a caller to pass one without the other. It closes the overlay and drives
// the EXISTING rebind orchestration, so every
// consequence (the seam call, the fail-once refusal, the restated start-up box, rebindNote's
// wording, the notices, the unknown-window honesty) is the heartbeat's own and no second set of
// strings exists to drift from it.
//
// The pick is recorded as the last observation BEFORE the seam is called, exactly as
// [Model.observeBinding] records one: without that, the very next beat on a multi-model server
// still resolving the old id would measure the picked model as a fresh change and bind it away
// again within one Interval.
//
// NAMING the model the session is already on is answered rather than ignored: an explicit act
// deserves an answer, where rebindNote's "" contract is about the observations nobody asked for. No
// picked ROW reaches it any more — that row is not offered — but "/model <id>" can still name one.
//
// It is also the ONE place a model pick is RECORDED (remember-model), and that is why the recording
// hangs off this function rather than off the rebind orchestration underneath it: [Model.applyRebind]
// is shared with the heartbeat, and a passive observation is news about the server rather than a
// choice — recording there would write config nobody asked for. Only a model the session is actually
// ON is offered to the seam: a refused rebind leaves the file describing the model still bound, and
// naming the bound one records at once, which is the human's only way to pin what the heartbeat (or
// start-up) chose for them.
func (m Model) bindPickedModel(picked heartbeat.ModelSummary) (tea.Model, tea.Cmd) {
	id, window := picked.ID, picked.ContextWindow
	m.picker = picker{}
	if id == m.opts.Model {
		m.transcript.addNote("already bound to " + displayModel(id))
		// Naming the model already bound binds nothing, but it is still a pick, and the only one a human
		// whose heartbeat (or start-up) put them here can make: the record runs on the bound path's own
		// terms below, and every skip that is not the renderer's — remember off, an unlisted entry, a
		// launcher-fronted one — stays the seam's to make silently.
		record := recordModelChoice(m.configHostOrNoop(), id)
		if record.saved {
			m.transcript.addNote(modelSavedNote)
		}
		if w, ok := record.warn(); ok {
			m.note(kindChoiceUnrecorded, contactEvent, w)
		}
		return m, nil
	}
	m.hb.observedModel, m.hb.observedWindow = id, window
	// Two halves of the effort observation, from two different sources on purpose. The DIALECT is the
	// last beat's, carried through rather than re-derived: it is a fact about the SERVER this pick
	// stays on, a pick has no beat of its own, and a zero here would tell the engine the server
	// advertises no thinking-effort dial at all (ADR 0060). The SET is the picked entry's own, because
	// the vocabulary is a fact about the MODEL: judging against it clears an override the target rules
	// out at the pick rather than a beat later, and leaves one the target still offers standing even
	// when the model being left excluded it (applyRebind, ADR 0060 D8).
	next, _ := m.applyRebind(rebindIntent{
		model: id, window: window, dialect: m.hb.observedDialect, effort: picked.EffortSupport,
	})
	if next.opts.Model == id {
		record := recordModelChoice(next.configHostOrNoop(), id)
		if record.saved {
			next.transcript.addNote(modelSavedNote)
		}
		if w, ok := record.warn(); ok {
			next.note(kindChoiceUnrecorded, contactEvent, w)
		}
	}
	return next, nil
}

// modelSavedNote is what a RECORDED pick says: the entry this session is on now names this model, so
// the next session on that server starts here without being asked. It names the key the way
// savedChoiceClause does, because the key is what the human will find in config.yaml — but it is a
// line of its own rather than a clause on the move's, because the line the move writes is
// [rebindNote]'s and that wording is shared with every observation nobody asked for.
const modelSavedNote = "model: saved — this server starts on it next time"

// recordModelChoice persists the model this session just bound as the one its entry comes back on,
// through the seam the binary backs. It is [recordServerChoice] in every respect that matters —
// called with what the human chose, answered with whether the binary WROTE, and never consulted
// about which entry that is or whether the file may carry the key — because the two recordings are
// one feature seen from the two classes of server apogee talks to.
//
// A failed write is a warning and nothing more: the session is already bound, and the recording is
// best-effort persistence of something that is already true. An unwired host records nothing and says
// nothing ([noopConfigHost]), which is the pre-remember-model behaviour every hand-built Options keeps.
func recordModelChoice(host ConfigHost, id string) choiceRecord {
	if id == "" {
		return choiceRecord{}
	}
	saved, err := host.RecordModelChoice(id)
	if err != nil {
		return choiceRecord{warning: "could not record the model choice: " + stripEscapes(err.Error())}
	}
	return choiceRecord{saved: saved}
}

// pickerCount is how many rows the open kind has RIGHT NOW — the count of the FILTERED view, read
// off the state the rows are derived from rather than off a captured list, and the one number the
// selection is clamped and wrapped against. Counting the painted rows rather than the offering
// behind them is what keeps the highlight inside what the pane actually shows.
func (m Model) pickerCount() int {
	return len(m.pickerFilteredView().rows)
}

// pickerFilteredView derives the open kind's rows and prunes them by the overlay's filter
// ([listSurface.view]). It is derived PER FRAME like the rows themselves, so a beat landing under an
// open filtered picker re-derives the offering, re-applies the filter and re-clamps the selection in
// one move — the unfiltered posture, unchanged.
func (m Model) pickerFilteredView() pickerView {
	return m.picker.view(m.pickerOfferingRows())
}

// ----------------------------------------------------------------------------
// Rendering
// ----------------------------------------------------------------------------

// renderPicker paints the open picker through the shared list surface (renderListPlaced,
// listsurface.go): a titled, bordered pane spanning the transcript slot's width (slotWidth) holding
// the rows and a key legend, the selected row highlighted, and — while one is typed — the filter on
// its title row. It returns "" when the picker is closed, so View treats it exactly like the
// /sessions browser's slot.
//
// What this file states is what only this pane knows — its slot in the frame, its name, its legend,
// its taste in rows and the rows themselves. How the filter is worded (overlayFilterTail) and the
// trade on a window too short for everything are the surface's.
func (m Model) renderPicker() string {
	view, _ := m.renderPickerPlaced()
	return view
}

// renderPickerPlaced is that paint with the painter's PLACEMENT beside it, for the pointer
// (popupPaneHit, mouse.go): a click reads the row it landed on off the numbers the painter spent
// rather than off a second arithmetic of its own. renderPicker above is this call with the
// placement dropped.
func (m Model) renderPickerPlaced() (string, popupPlacement) {
	c, ok := m.pickerListContent()
	if !ok {
		return "", popupPlacement{}
	}
	view, place, _ := m.renderListPlaced(c)
	return view, place
}

// pickerListContent is everything the picker says about itself to the shared list surface — its
// slot, its name with the filter riding it, the body a kind that asks shows under it, its legend,
// its taste in rows, the FILTERED rows and
// which of them the highlight is on, with the legend and the zero-match row the filter's state
// calls for (listContent.statingFilter). Typing reaches the filter in every state the open picker has,
// so the caret always shows. ok is false with the overlay closed, which is what makes both renders above answer with
// nothing rather than with a pane.
func (m Model) pickerListContent() (listContent, bool) {
	c, ok := m.pickerOfferedContent()
	if ok && m.picker.kind == pickerAdoption && m.adoptionRuleHidden(c) {
		// The adopt answer is withheld while the frame hides any of the rule (acceptAdoption), and
		// the legend says what gives it back. Both legends take the one row, so the swap moves nothing.
		c.hint = adoptionEnlargeHint
	}
	return c, ok
}

// pickerOfferedContent is pickerListContent before the adoption pane's legend swap: the content the
// open kind's [pickerOfferings] row states. It is the call that asks whether this frame hides any of
// an Allow rule (adoptionRuleHidden), so that question is answered from the very spec the pane is
// painted from, without re-entering pickerListContent.
func (m Model) pickerOfferedContent() (listContent, bool) {
	if !m.picker.open {
		return listContent{}, false
	}
	rows := m.pickerRows()
	offering := pickerOfferings[m.picker.kind]
	c := listContent{
		pane:      panePicker,
		title:     m.pickerTitle(),
		titleTail: overlayFilterTail(m.picker.filter, true),
		hint:      pickerHintFor(m.picker.kind),
		rowCap:    maxPickerRows,
		rows:      rows,
		answers:   offering.answers,
		selected:  m.picker.highlight(len(rows)),
	}
	if offering.body != nil {
		c.body = offering.body(m)
	}
	if offering.bodyFaintTail != nil {
		c.bodyFaintTail = offering.bodyFaintTail(m)
	}
	return c.statingFilter(m.picker.filter.value(), pickerOfferings[m.picker.kind].noun, len(rows)), true
}

// pickerTitle names what is being switched — the open kind's [pickerOfferings] title. For the
// model picker that includes on which host, the same label the footer and the start-up box use
// (hostDisplay), so a session with two servers configured can never mistake which one's offering
// it is looking at. The server picker needs no such qualifier: its rows name the hosts themselves.
func (m Model) pickerTitle() string {
	return pickerOfferings[m.picker.kind].title(m)
}

// pickerRows is the row list the popup module PAINTS: the open kind's offering with the overlay's
// filter applied (pickerFilteredView). It is the rows consumer of the one filtered view, so what the
// pane shows, what pickerCount counts and what acceptPicker takes can never be three different
// lists.
func (m Model) pickerRows() []popupRow {
	return m.pickerFilteredView().rows
}

// pickerOfferingRows composes the kind's FULL row list — the offering before the filter prunes it,
// as the open kind's [pickerOfferings] row derives it. Each kind emits its own fixed column schema
// and the module owns the alignment, along with the marker, the highlight, the truncation and the
// scroll windowing; cells arrive plain and escape-stripped, as its contract requires — a model id is
// the SERVER's text and a profile name the LAUNCHER's, so both are sanitized here rather than
// trusted.
func (m Model) pickerOfferingRows() []popupRow {
	return pickerOfferings[m.picker.kind].rows(m)
}

// modelRows is one row per OFFERED model (offeredModels — everything advertised but the binding this
// session already has): the id as the footer renders it (displayModel, so the pane and the chrome
// beside it can never name the same model two different ways), and its context window when the
// server named one. Two cells — ["model", "— 32k"] — so the windows line up in one column however
// long the ids beside them run, and a model whose window the server did not state leaves an empty
// cell rather than a short row. No row needs a "· current" mark, because the current one is not
// among them.
func (m Model) modelRows() []popupRow {
	offering := m.offeredModels()
	rows := make([]popupRow, 0, len(offering))
	for _, offered := range offering {
		window := ""
		if tokens := format.Tokens(offered.ContextWindow); tokens != "" {
			window = "— " + tokens
		}
		rows = append(rows, popupRow{stripEscapes(displayModel(offered.ID)), window})
	}
	return rows
}

// serverRows is one row per configured server: the name the human gave it (which is also the switch
// argument and the footer alias afterwards) with the endpoint it stands for spelled out beside it,
// and the "· current" mark on the entry this session is BOUND to (by name, [Model.currentServerRow]'s
// comparison). The endpoint is shown rather than hidden behind the alias because a switch is exactly
// the moment a name is worth resolving to a URL — but it is display here and never identity, so a
// sibling entry sharing that URL is drawn unmarked and can be switched onto.
// Three cells — ["name", "— endpoint", "· current"] — so the endpoints start at one column whatever
// the aliases measure; the mark is an empty cell on every server but one, and when the session is on
// none of them that third column collapses away.
//
// A server carrying a measured summary ([ServerChoice.Stats], ADR 0085) gains a FOURTH cell after
// the mark — ["name", "— endpoint", "· current", "· ttft 1.8s · 42 tok/s · 2/20 failed"] — so the
// summaries line up in one column and the painter's right-hand truncation reaches the summary before
// it could reach the mark. When the pane is too narrow for every row the endpoint cell empties and
// its column collapses (fitServerRows). With no summary on any row the rows are the three cells
// above, unchanged.
func (m Model) serverRows() []popupRow {
	servers := m.servers()
	compose := func(withEndpoint bool) []popupRow {
		rows := make([]popupRow, 0, len(servers))
		for _, choice := range servers {
			current := ""
			if choice.Name == m.opts.HostAlias {
				current = currentRowCell
			}
			endpoint := ""
			if withEndpoint {
				endpoint = "— " + stripEscapes(choice.Endpoint)
			}
			row := popupRow{stripEscapes(choice.Name), endpoint, current}
			if summary := serverSummaryCell(choice.Stats); summary != "" {
				row = append(row, summary)
			}
			rows = append(rows, row)
		}
		return rows
	}
	return m.fitServerRows(servers, compose)
}

// modePickerTitle names what the pane offers: the session's own autonomy ladder, the same four
// rungs Shift+Tab cycles, said in the terms the choice is actually made in.
const modePickerTitle = "autonomy mode — how much apogee does without asking"

// modeRows is one row per rung of the autonomy ladder, in the order Shift+Tab walks it
// ([domain.ModeLadder] — one list, so the offering and the cycle can never disagree). Each row
// leads with the marker the footer paints for that rung (modeMarker: the same glyph and the same
// word, so the pane and the chrome underneath it can never name a mode two different ways) and
// says what the rung permits. Two cells, so the sentences start at one column under the shortest
// and the longest marker alike.
func modeRows(th theme) []popupRow {
	ladder := domain.ModeLadder()
	rows := make([]popupRow, 0, len(ladder))
	for _, mode := range ladder {
		rows = append(rows, popupRow{modeMarker(th, mode), "— " + modeGloss(mode)})
	}
	return rows
}

// modeGloss says what a rung permits in THIS session, which is not what scheduleModeGloss says
// about the same word inside a Firing: there is a human here to answer, so the two middle rungs are
// told apart by what they still ASK about rather than by what fails unattended.
func modeGloss(mode domain.Mode) string {
	switch mode {
	case domain.ModePlan:
		return "reads and reports; writes only its scratch dir"
	case domain.ModeAskBefore:
		return "asks first for every edit outside its scratch dir and every command"
	case domain.ModeAllowEdits:
		return "edits files on its own; commands still ask"
	case domain.ModeAuto:
		return "edits and runs commands on its own, inside the fence"
	}
	return ""
}
