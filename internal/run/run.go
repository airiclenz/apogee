package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"sync"
	"time"

	"github.com/airiclenz/apogee/internal/agent"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/gitexec"
	"github.com/airiclenz/apogee/internal/refs"
	"github.com/airiclenz/apogee/internal/sanitize"
	"github.com/airiclenz/apogee/internal/session"
	"github.com/airiclenz/apogee/internal/snapshot"
	"github.com/airiclenz/apogee/internal/title"
	"github.com/airiclenz/apogee/internal/tools"
	"github.com/airiclenz/apogee/internal/undo"
)

// ErrMode is returned when a Spec names an autonomy mode a Firing may not run in. A Firing
// runs read-only except for its own scratch dir (Plan) or confined-and-unattended (Auto);
// Ask-Before and Allow-Edits both exist to consult a human, and there is none (ADR 0033,
// decision 2).
var ErrMode = errors.New("apogee: a firing runs in plan or auto mode only")

// Spec is one Firing's complete input. The Config is composed by the CALLER — endpoint,
// model, workspace, mode, confinement posture, tools, Reactions — because only the caller
// knows the binding a Firing should run against; Once overrides just the delegates that
// assume a human (see the package doc).
type Spec struct {
	// Config is the agent construction surface. Its Approver, Asker and Presenter fields are
	// replaced by Once; its Events sink is WRAPPED, not replaced — Once's eventTap forwards
	// every Event on to it (nil ⇒ discarded) while catching what the Result cannot recover
	// once the run is over. Everything else is used as given.
	Config domain.Config

	// Prompt is the user message the Firing submits; ContinueCutOff may add one more. It is unused with Recipe set — the
	// launch carries its own text — and every Driver leaves it empty then.
	Prompt string

	// Recipe is the recipe launch this Firing makes instead of submitting Prompt as a message
	// (ADR 0087 D6): the Agent's own StartRecipe binds the recipe's inputs from its Text (the line
	// after "/<id>", empty when the recipe needs none) and opens the Exchange, whose first Step runs
	// the recipe as a blocking Workflow and hands the model the launch line plus the result lines.
	// Its Background is ignored: a Firing has no background seat (ADR 0089 D1), so the launch
	// always blocks it. With no Asker (see the package doc) a required input Text leaves unbound
	// fails the launch before anything is sent, and an `ask` stage takes its declared default,
	// which its result line says. nil ⇒ Prompt is an ordinary message, and a prompt that opens
	// with a recipe's "/<id>" still launches it through the loop's own grammar.
	Recipe *domain.RecipeLaunch

	// ScheduleID and ScheduleName are the Schedule identity stamped onto the saved record's
	// browsable Meta (ADR 0033). Both empty ⇒ the record is an ordinary session, which is
	// what a bench or a bare `apogee headless` run wants.
	ScheduleID   string
	ScheduleName string

	// Store persists the Firing's record at completion. nil ⇒ the run is not persisted at
	// all (the bench case, `--no-save`), Result.SessionID stays empty, and no snapshot store is
	// opened either — a store filed under a record nothing keeps is one nothing can reach, so
	// the run takes the in-memory funnel journal and reports snapshot.ReasonNoRecord.
	Store *session.Store

	// RecordID is the id the saved record is filed under, minted by the CALLER before the
	// Firing starts so anything the caller keys on that id — the Firing's scratch dir, and the
	// undo snapshot store this run images its workspace into — exists under the same name from
	// the first tool call. With a Store, the id is also HELD (session.Store.Hold) for the whole run,
	// so no other door rewrites the record's journal under a live Firing, and a Firing whose id
	// another instance already holds is refused before its first Turn. Empty ⇒ Once mints one at
	// completion, as it always has, and the run takes the in-memory funnel journal because there
	// is no id to name a store with; the bench and every caller that keys nothing on the id leave
	// it empty.
	RecordID string

	// Title overrides the record's title. Empty ⇒ Once derives one: "<schedule name> —
	// <HH:MM>" in local time when the Schedule identity is present, so a Schedule's runs
	// read chronologically under its name, else the first-prompt heuristic.
	Title string

	// Currency is the configured `currency:` label (ADR 0093 decision 6) the saved record's usage is
	// priced in: it is written onto Meta.Currency beside Meta.Usage, so an amount is never read under
	// a label other than the one it was written in. Empty ⇒ the record carries no label, which a
	// bench or any caller that configures no price can leave.
	Currency string

	// Now is the clock behind the derived title and the record's timestamps; nil ⇒
	// time.Now. It exists so a test pins both without touching the machine clock — the
	// injectable-clock shape session.Store and the TUI's session host already use.
	Now func() time.Time

	// DelegationTarget is the Sub-agent server every delegation this Firing spawns routes to
	// (ADR 0045), resolved WHOLE by the caller — endpoint, key, model, window, fan-out width,
	// profile, posture — exactly as the TUI's heartbeat resolves it. nil ⇒ nothing is routed
	// and every child runs on the session's own Upstream with the session's posture, which is
	// what every Firing did before this field existed. The engine still reads no config
	// (ADR 0031): the Driver resolves the target, this seam only carries it.
	DelegationTarget *agent.DelegationTarget

	// Generation carries the two user lanes this Firing arms — the observe and sync Reactions the
	// user's `reactions:` file resolved to (ADR 0076 A8) — handed WHOLE, as the Driver's one
	// division of its list made them (domain.LanesOf). It is the ONE route the lanes take into a
	// Firing: Once seeds both into the Agent it constructs (Config.Observe and Config.Sync, the
	// construction seed agent.New arms before it announces the session), so the sync lane is armed
	// inside the loop from the first Step, and a Driver never writes Config.Reactions — that field is
	// the engine's own construction-time set, and a list written to both would arm every entry twice.
	//
	// Only Observe and Sync are read. Floor, Bypass and ContextFillNotice stay as the caller composed
	// them on the Config, so a Generation that left them at their zero cannot switch every guard back
	// on under a Config that had switched them off.
	//
	// It is a field of its own rather than written straight onto the Config because the observe lane
	// has a second holder: the Config's ObserveRunner, built over the list Config.Observe names. Once
	// hands the Runner this lane (ObserveRunner.Replace) before construction when it differs from that
	// list — and only then, because a Replace retires the Runner's running generation. Both lanes
	// empty ⇒ nothing is armed and the run is byte-for-byte what it was before this field existed.
	Generation domain.Generation

	// DelegationSeat is what the orientation block TELLS the model about that far seat — the
	// host's own words for it (ADR 0069). nil ⇒ the block names only the session seat. It is
	// carried independently of the target above, because the two are different kinds of fact:
	// the target is the dial a spawn builds from, this is display text. A seat named without a
	// target describes a place nothing routes to, and that is the Driver's call to make.
	DelegationSeat *agent.DelegationSeat

	// Fallback is the Server fallback of the run's own seat (ADR 0105): the resolver the Agent
	// consults before it abandons a Turn for a fault that is its server's own, built by the caller
	// from the bound entry's `fallback:` list. nil ⇒ none, and a Turn is abandoned exactly as before
	// this field existed. The engine still reads no config (ADR 0031): the Driver resolves the
	// fallback servers, this seam only carries the resolver.
	Fallback agent.FallbackResolver

	// Journal opens the Firing's live Event journal (ADR 0103) — the file a watcher follows while
	// the run is in flight. Once calls it only for a run that HOLDS its record (a Store and a
	// RecordID, and the hold taken), immediately after the hold, and ends the journal after the
	// final save and before the hold is released, so the journal exists exactly while the record is
	// held. nil ⇒ no journal: the bench, every test that keeps none, and a Driver that keeps no
	// record (`--no-save`) all leave it nil, and a run with no Store never calls it either way.
	Journal JournalOpener

	// Budget bounds how long the Firing may go on, checked only BETWEEN Turns: a Turn that has
	// started always finishes, and nothing it did is rolled back. Its zero value sets no budget,
	// and the run is then driven exactly as it always was. Result.BudgetStop reports a stop.
	Budget Budget

	// ContinueCutOff asks for one continuation of a final reply the output cap cut off (ADR 0046,
	// amendment of 2026-12-19): when the Exchange ends on an answer whose finish reason is "length" —
	// not on a fault, a cancel or a budget — Once submits one more user message asking the model to go
	// on, and drives that Exchange under the same Budget and clock. A continuation cut off as well ends
	// the Firing faulted. The model reads text its caller never wrote, so it is the Driver's to ask
	// for: `apogee headless` does, Bypass included; the daemon and `/schedule` leave it false, and
	// their runs end on the first reply, cut or whole.
	ContinueCutOff bool
}

// Budget is a Firing's optional run budget: how many Turns it may take and how much wall time it
// may spend. Each field's zero (or a negative value, which a Driver refuses before it gets here)
// means that budget is not set. Once checks both at every Turn boundary the Exchange is not yet
// finished at; when either is reached it ends the Exchange there, keeping every finished Turn,
// saves the record as it saves any other, and names the budget on Result.BudgetStop. A Turn that
// itself ends the Exchange ends the run normally, even one that reached a limit exactly — unless its
// reply was cut off and Spec.ContinueCutOff would go on: the budget is checked before that, too.
//
// The fields are Driver-neutral facts about the run (ADR 0031): which Driver sets them, from which
// flag or key, is that Driver's own business.
type Budget struct {
	// MaxTurns is how many Turns the run may take, counted as Result.Turns counts them.
	MaxTurns int
	// MaxWallTime is how long the run may go on, measured on Spec.Now from the moment Once was
	// entered.
	MaxWallTime time.Duration
}

// The budget names a BudgetStop carries.
const (
	// BudgetMaxTurns names the Turn budget (Budget.MaxTurns).
	BudgetMaxTurns = "max-turns"
	// BudgetMaxWallTime names the wall-time budget (Budget.MaxWallTime).
	BudgetMaxWallTime = "max-wall-time"
)

// BudgetStop reports the budget that ended a Firing at a Turn boundary: which one, and the limit
// it was set to.
type BudgetStop struct {
	// Budget is BudgetMaxTurns or BudgetMaxWallTime.
	Budget string
	// Limit is the limit that was reached, spelled as its budget is: a whole count ("2") for the
	// Turn budget, a Go duration ("1h30m0s") for the wall-time one.
	Limit string
}

// isSet reports whether b sets any budget at all.
func (b Budget) isSet() bool {
	return b.MaxTurns > 0 || b.MaxWallTime > 0
}

// reached returns the budget a run that has finished turns Turns has reached, or nil when it has
// reached none. The Turn budget is checked first, so a boundary that reaches both names that one.
// elapsed is read only when the wall-time budget is set, so a run with a Turn budget alone never
// reads the clock here.
func (b Budget) reached(turns int, elapsed func() time.Duration) *BudgetStop {
	if b.MaxTurns > 0 && turns >= b.MaxTurns {
		return &BudgetStop{Budget: BudgetMaxTurns, Limit: strconv.Itoa(b.MaxTurns)}
	}
	if b.MaxWallTime > 0 && elapsed() >= b.MaxWallTime {
		return &BudgetStop{Budget: BudgetMaxWallTime, Limit: b.MaxWallTime.String()}
	}
	return nil
}

// runWithin drives a to the end of its Exchange. Without a budget it is the Agent's own Run,
// untouched. With one it drives Step itself — the Step-driving form Run wraps, which for a
// top-level Agent differs from Run in nothing, since every bound and mailbox Run adds belongs to a
// delegate — and after each Turn that left the Exchange open it checks the budget. On a hit the
// Exchange is closed keeping its finished Turns (Agent.SettleExchange), so the record that follows
// is saved at a clean boundary, and the Turn that reached the budget is the one returned.
func runWithin(ctx context.Context, a *agent.Agent, b Budget, elapsed func() time.Duration) drive {
	if !b.isSet() {
		step, err := a.Run(ctx)
		return drive{step: step, err: err}
	}
	for {
		step, err := a.Step(ctx)
		if err != nil || step.Status != domain.StatusTurnComplete {
			return drive{step: step, err: err}
		}
		if stop := b.reached(step.TurnIndex+1, elapsed); stop != nil {
			a.SettleExchange()
			return drive{step: step, stop: stop}
		}
	}
}

// JournalStart is what a Firing's live Event journal opens with: the record it belongs to and the
// facts its opening frame carries (ADR 0103 decision 3). Entries is always 0 — a Firing never
// resumes a record, so its journal follows a record with no transcript before it. Model and
// ContextWindow are the run's binding as the journal opens, from the Firing's domain.Config, so a
// watcher measures the run against its own model and window.
type JournalStart struct {
	// RecordID is the held record's id — the journal's file name and its lines' session.
	RecordID string
	// Title is the title the record will carry (Spec.title at the run's start).
	Title string
	// Workspace is the workspace the run edits, as the record's Meta.Workspace names it.
	Workspace string
	// Entries is how many transcript entries the record held when the journal was born.
	Entries int
	// Model is the model the run is bound to (Config.Model); "" means unknown.
	Model string
	// ContextWindow is that model's context window in tokens (Config.Context.MaxContextTokens);
	// 0 means unknown.
	ContextWindow int
}

// LiveJournal is one open live Event journal as Once drives it. Wrap installs the sink it forwards
// every Event to and returns the sink to emit into; Prompt writes the Firing's prompt line (prompts
// are not Events, ADR 0025); End writes the closing frame and takes the journal down — its file
// closed and removed. None of the three returns an error: a journal that cannot be written never
// fails the run, so its trouble is the opener's to report, in the Driver's own voice.
type LiveJournal interface {
	Wrap(inner domain.EventSink) domain.EventSink
	Prompt(text string, interjection bool)
	End()
}

// JournalOpener opens the live Event journal for start, or returns nil when it could not — having
// already said why on the Driver's report line — and the Firing then runs without one.
type JournalOpener func(start JournalStart) LiveJournal

// Result reports what one Firing did. It is returned even when the run failed, so a caller
// can report the partial outcome rather than only the failure.
type Result struct {
	// SessionID is the saved record's id, empty when the Spec carried no Store.
	SessionID string
	// Title is the record's title — the Spec's, or the one Once derived.
	Title string
	// FinalText is the Firing's answer: the text of the run's final TOP-LEVEL assistant
	// message, empty when the run produced none (cancelled mid-tool, errored before an
	// answer). A reply that was cut off and continued (Spec.ContinueCutOff) is both parts, joined
	// (joinReplies). Two halves to its contract, and a caller must honour both. It is RAW model
	// output — a surface escape-strips it at its own render seam, this library does not
	// (ADR 0010: the answer crosses as plain data). And it is top-level ONLY: a
	// sub-agent's message (Depth > 0) reports to its parent, not to the Firing's caller,
	// so it never fills this field.
	FinalText string
	// CutOff reports that the Firing's last top-level reply ended at the output cap (finish reason
	// "length"), so FinalText stops short of its end. It is independent of Faulted: a long answer cut
	// short is still committed as one, and CutOff alone says it is not whole. A continuation that ran
	// to its end clears it; one that never got to a reply of its own leaves it set.
	CutOff bool
	// Turns is how many Turns the run took (the final Turn's index plus one), a continuation's
	// included.
	Turns int
	// Denied is how many gated actions the fail-safe denier refused. A non-zero count on a
	// Plan Firing means the model kept reaching past its read-only floor (scratch dir aside —
	// a write there runs, ADR 0012 second loosen); on an Auto Firing
	// it means the run needed a human it did not have.
	Denied int
	// Faulted reports that the Firing's final Turn was ABANDONED (domain.StepResult.Faulted):
	// the Exchange reached its boundary, so Err is nil and FinalText is whatever the run last
	// said, but that text is NOT the answer to the prompt. A caller that treats FinalText as the
	// product must read this first — it is the one field that tells the two apart.
	Faulted bool
	// Fault is why that final Turn was abandoned — the Agent's LastFault(), which is the very
	// ErrorEvent text an attached event sink already saw. Empty when Faulted is false, and empty
	// on the rare fault that surfaced no ErrorEvent at all, which a caller renders as a fault
	// naming no cause rather than as no fault.
	Fault string
	// SubAgents reports how full each delegated run's context got and what it spent, one entry
	// per sub-agent run, in FINISH order (so a nested run precedes the run that spawned it). It
	// is flat: the entries carry no nesting, because a reading belongs to exactly one run and
	// never rolls up. Runs that reported no usage at all are absent, and a Firing that delegated
	// nothing carries none.
	SubAgents []SubAgentUsage
	// Usage is the Firing's OWN cumulative token accounting — the top-level agent's totals for
	// the whole run, compaction folds included. It is the spend beside Meta.CtxUsed's fill: the
	// fill says how full the window ended, these totals say what the run cost to get there. A
	// delegated run's spend is its own and is absent here (SubAgents carries it), so a
	// session-wide figure is the sum across the two — which Once itself takes when it writes
	// the record (Meta.Usage plus Meta.DelegateUsage), and a caller reading the Result takes
	// for itself.
	Usage Usage
	// Currency is the label Usage's and every SubAgents entry's CostMicros is priced in — the
	// Spec's Currency, the same label Once writes onto Meta.Currency — so a Driver reporting the
	// amount names the label it was written in (ADR 0093 decision 6). It is empty on the exits
	// that ran nothing, and a Driver shows no label for a reading with no priced call.
	Currency string
	// ContextFiles is what the session's workspace context files contributed — one note per
	// loaded or unreadable file, plus what the standing system content they ride in costs
	// against its Budget share. It is measured at SESSION CONSTRUCTION, the same boundary an
	// interactive session measures at, so it describes what the Firing was given rather than
	// what it did. It rides out on every Result a constructed session produced, the
	// submit-failure exit included — a run that never sent a byte still reports what it
	// loaded; the exits that have no Agent to ask carry the zero report. Nothing here is
	// rendered by this library: the notice's wording belongs to the Driver.
	ContextFiles domain.ContextFilesReport
	// ContextCost is what apogee itself put in front of the model at Turn 1 — the standing
	// system content and the tool surface, piece by piece (ADR 0079). It is taken IDLE, after
	// construction and every pre-run setter but before the first Step, so it is the estimate over
	// the bytes about to go on the wire and never a measurement: Calibrated is false on every
	// Firing, and Turn1Usage beside it is the measured figure. Like ContextFiles it rides out on
	// every Result a constructed session produced, the submit-failure exit included; the exits
	// that have no Agent to ask carry the zero report. Nothing here is rendered by this library.
	ContextCost domain.ContextCost
	// Turn1Usage is the server's own accounting for the Firing's FIRST top-level call — the
	// measured twin of ContextCost, plus the user's prompt. It is the event's per-call figures
	// (PromptTokens, CachedPromptTokens), never a cumulative one, so a maintenance call the engine
	// made ahead of the first Turn does not fold into it. Its Calls is 1 when a reading landed
	// and 0 when the run never reached its first call or the Upstream reported no usage.
	Turn1Usage Usage
	// Wrote is the account of what the Firing CHANGED on disk: every path the run's writes
	// touched, in the order each was first written and with no path repeated — deletes and
	// move sources included, since the write funnel journals those too. It is taken after the
	// loop returns, faulted runs included: a faulted Auto run is exactly the one whose writes
	// a human needs to see. An empty slice means the run recorded no write.
	//
	// It is a REPORT, never a handle: paths only, so nothing can revert from it, and taking it
	// costs no filesystem work. The revert itself lives elsewhere: where the Driver opened the
	// session's snapshot store, the journal behind this list outlives the Firing and `apogee undo`
	// can reach it (ADR 0074), and UndoNote below says when it could not. Nothing here is rendered
	// by this library: how the list reads belongs to the Driver.
	Wrote []string
	// UndoNote is WHY this Firing's undo journal is the in-memory funnel one of ADR 0051 rather
	// than the snapshot-backed store of ADR 0074: snapshot.OpenJournal's own reason
	// ("undo-snapshots is off", "git not found", "workspace mismatch"), snapshot.ReasonNoRecord
	// ("no record kept") for a Spec that carried no Store, or the text of the error a store that
	// would not open reported. It is EMPTY when snapshots ARE in force, and that is
	// the one state in which anything can be reverted after the process has gone: only a
	// persisted journal outlives the run that wrote it.
	//
	// A Driver reads it as the gate on offering `apogee undo <session-id>` beside Wrote — the
	// verb is offered when this is empty and a record was saved — and as the reason to name when
	// it cannot. Like every other field here it is a REPORT: nothing is rendered by this library,
	// and the wording of the offer belongs to the Driver.
	UndoNote string
	// Err is the run's own error — the loop's failure, or the cancellation that stopped it
	// before an answer. It is nil on a Firing that reached its answer, even one whose
	// record then failed to save (that failure is the returned error only).
	Err error
	// Workflow is how the Workflow Spec.Recipe launched ended, read off its workflow_phase events;
	// the zero value on a Firing that launched no recipe. It is a REPORT like every field here: the
	// run's error does not carry a stopped or all-blocked workflow, because the Firing itself went
	// on to its answer, and what such an ending means to its caller is the Driver's to decide.
	Workflow WorkflowOutcome
	// BudgetStop names the budget (Spec.Budget) that ended the Firing at a Turn boundary, and its
	// limit; nil on every other exit, a run that finished its Exchange within budget included. A
	// budget stop is not an error: Err stays nil, Turns counts the Turns kept, and the record is
	// saved as it is for any other run.
	BudgetStop *BudgetStop
}

// WorkflowOutcome is how a Firing's recipe Workflow ended: its id, the phase it ended on, and how
// many of its items finished on a receipt and how many of those were blocked. The counts are the
// end phase's tally (domain.WorkflowTally), the one the model's note on the Workflow reports: only
// fan-out items count, each by the receipt its latest round ended on; verify and merge receipts,
// and a script, ask or pick stage, are never items.
type WorkflowOutcome struct {
	// ID is the Workflow's id, empty when none started — no Spec.Recipe, or a launch that could not
	// run (its refusal is the line the model read instead of the result lines).
	ID string
	// End is the phase the Workflow ended on — domain.WorkflowFinished, WorkflowStopped or
	// WorkflowFailed — and empty while it had not ended.
	End domain.WorkflowPhase
	// Items is how many items finished on a receipt, a resumed one included: the tally's ok,
	// partial and blocked, never its unfinished. Zero until a finished or stopped end phase.
	Items int
	// Blocked is how many of those items ended on a blocked receipt.
	Blocked int
}

// Usage is one agent's CUMULATIVE token accounting for a whole run — domain.Usage under the
// name this package's callers already read it by. Its doc carries the semantics; what the
// Firing adds is WHOSE figure this is: a caller READS it off the latest UsageEvent the agent
// stamped rather than summing the stream (eventTap.noteUsage folds it with Adopt), so the
// figure is whole even for an observer that joined late — and it counts the maintenance work
// a Compaction fold does, which no fill reading shows.
//
// It is per-agent as REPORTED: a sub-agent starts from zero and its totals stay its own on
// Result.SubAgents, so Result.Usage is the top-level agent's alone. The session-wide sum is taken
// once, where the record is written: Once folds the delegated runs' counters into the record's
// Meta.DelegateUsage beside this figure's Meta.Usage, because an unattended record has no Driver
// to take that sum for it.
type Usage = domain.Usage

// SubAgentUsage is one finished sub-agent run's context fill and cumulative spend. It exists
// because both are otherwise unobservable to a Firing's caller: the child fills a window of its
// OWN and spends tokens of its own, so the Firing's readings (the record's CtxUsed, Result.Usage)
// say nothing about them, and the child Agent is discarded the moment its run ends.
type SubAgentUsage struct {
	// Used is the run's final fill: the token total of the LAST usage its Turns reported,
	// never a sum across them — each Turn restates the whole fill, it does not add to it.
	Used int
	// Limit is the window that fill sits in: the CHILD's own, as its readings reported it —
	// which for a delegation routed to the Sub-agent server (ADR 0045) is the Delegation
	// target's window and NOT the Firing's, a routed child working against a window of its
	// own. A run whose readings named no window falls back to the Firing's
	// Context.MaxContextTokens, which is the right answer for every unrouted child (it
	// inherits the parent's Config verbatim). 0 means neither named one; a fill only
	// means something beside its limit, so a surface omits the reading rather than
	// spelling it against nothing.
	Limit int
	// Task is the first line of the delegated task, "" when the call carried none. Like
	// FinalText it is RAW model output — a surface escape-strips it at its own render seam.
	Task string
	// Name is the delegation's OPTIONAL short name, "" when it has none — the signal to fall back
	// to Task, which is what every surface did before names existed. TWO events feed it and they
	// never compete: the delegating sub_agent call's own name argument (ToolCallEvent) when the
	// model gave one, else the name the out-of-band naming call generated for it while it ran
	// (SubAgentNamedEvent, ADR 0068), which is emitted only for a delegation whose call named
	// nothing. Which of the two filled it is not recorded, because no reader has a reason to
	// treat them differently: both are a name for this run.
	//
	// RAW model output on the same terms as Task, whichever event carried it: a surface
	// escape-strips and clips it at its own render seam.
	Name string
	// Model is the model this run went to when that is NOT the model the Firing itself is bound
	// to — a delegation routed to the Sub-agent server (ADR 0045) — and "" when the two match,
	// which is every run with routing off and every same-model target. The comparison is made
	// here rather than at a render seam so the reading carries its own answer to "is this worth
	// saying": a surface prints the field when it is set and adds no cell when it is not, which
	// is the self-hiding rule Used/Limit already answer to.
	//
	// It is a server-reported id (the heartbeat resolves it), so a surface treats it as wire data
	// and makes it line-safe at its own render seam exactly as it does Task and Name.
	Model string

	// Usage is this run's CUMULATIVE accounting, on the type's terms exactly (its doc carries
	// the semantics): the child's own totals, latest-wins from its own events, counting only the
	// calls IT made. It is EMBEDDED so a caller reads a run's spend beside the fill it produced
	// (r.TotalTokens) and still lifts the whole figure as one value (r.Usage) for a Sum or a
	// surface that renders any agent's spend the same way. Zero throughout when the child's
	// Upstream reported no usage.
	Usage
}

// openRecordJournal opens the undo store a SAVED run images its workspace into, under the id its
// record will be filed under (ADR 0074). It is Once's one call into the snapshot package, split
// out so the no-Store case above reads as the decision it is rather than a branch around an
// argument list. The error OpenJournal reports for a store that would not open is folded into the
// same answer every other "no snapshots here" case gets: the in-memory funnel journal, with the
// error's own text as the reason.
func openRecordJournal(ctx context.Context, spec Spec, cfg domain.Config) (*undo.Journal, string) {
	journal, reason, err := snapshot.OpenJournal(
		ctx, gitexec.OS(), cfg.ConfigDir, spec.RecordID, cfg.WorkspaceDir, cfg.UndoSnapshots)
	if err != nil {
		return undo.New(), err.Error()
	}
	return journal, reason
}

// holdRecord takes the live-instance hold on the record a saved run is filed under
// (session.Store.Hold) and returns its release, which is always safe to call. A Spec with no
// Store or no RecordID has no record to hold before completion, so it takes nothing. The only
// error is a *session.HeldError — another holder is live, and a second writer over its journal is
// exactly what the hold exists to prevent. Any other refusal (an id that cannot name a file,
// session.ErrInvalidID) runs the Firing unheld, so Store.Save reports it at completion exactly as
// it does for a run the hold never touched.
//
// isHeld reports whether the hold was actually taken: only a held record may open its live Event
// journal (Spec.Journal), since the journal's truncating open is safe only under the hold.
func holdRecord(spec Spec) (release func() error, isHeld bool, err error) {
	noHold := func() error { return nil }
	if spec.Store == nil || spec.RecordID == "" {
		return noHold, false, nil
	}
	release, err = spec.Store.Hold(spec.RecordID)
	var held *session.HeldError
	switch {
	case errors.As(err, &held):
		return nil, false, held
	case err != nil:
		return noHold, false, nil
	}
	return release, true, nil
}

// lanesRefused opens every error a Firing reports for reaction lanes the engine will not arm, whichever
// step refused them: the observe hand-over seedLanes makes, or agent.New's own seed validation.
const lanesRefused = "apogee: arm the firing's reaction lanes"

// seedLanes writes the two user lanes a Firing arms (Spec.Generation) onto cfg as the Agent's
// construction seed (Config.Observe, Config.Sync) — only those two: Floor, Bypass and
// ContextFillNotice stay as the caller composed them. Two empty lanes leave cfg untouched, so a
// Firing that arms nothing seeds nothing.
//
// The observe lane has a second holder, the Runner cfg.ObserveRunner names, built over cfg.Observe.
// When the lane differs from that list — compared as the Agent compares a swapped-in one, every field
// the Runner builds a worker out of — the Runner is handed it (ObserveRunner.Replace) here, before
// construction, and New never does. The lanes are checked first with the engine's own seed check
// (agent.ValidateSeed, over cfg.WorkspaceDir), so a seed construction would refuse is never swapped
// into the Runner and is refused with construction's own *agent.SeedRefusedError. Equal lists hand
// nothing: a Replace retires the Runner's running generation.
func seedLanes(cfg *domain.Config, lanes domain.Generation) error {
	if len(lanes.Observe) == 0 && len(lanes.Sync) == 0 {
		return nil
	}
	if runner := cfg.ObserveRunner; runner != nil && !reflect.DeepEqual(cfg.Observe, lanes.Observe) {
		if err := agent.ValidateSeed(lanes, cfg.WorkspaceDir); err != nil {
			return err
		}
		if err := runner.Replace(lanes.Observe); err != nil {
			return err
		}
	}
	cfg.Observe, cfg.Sync = lanes.Observe, lanes.Sync
	return nil
}

// Once performs one Firing and returns its Result: it validates the mode, constructs a
// FRESH Agent (no state is carried between Firings — ADR 0033, decision 5), submits the
// prompt, drives the loop to the quiescent boundary — or, with a Spec.Budget, to the Turn
// boundary that budget is reached at (Result.BudgetStop) — and saves the resulting session
// record once, at completion.
//
// It returns the Result and an error. The two are deliberately separate: a run failure is
// reported on BOTH (Result.Err and the returned error), while a persistence failure after
// a successful run is the returned error alone — the Firing did its work, only the record
// did not land. A failed or cancelled run still saves whatever completed, so an unattended
// run is never silently lost; the record notes the interruption through its ordinary state
// (a snapshot taken mid-task), not through any new record field.
func Once(ctx context.Context, spec Spec) (Result, error) {
	if spec.Config.Mode != domain.ModePlan && spec.Config.Mode != domain.ModeAuto {
		return Result{}, fmt.Errorf("%w (got %q)", ErrMode, spec.Config.Mode)
	}

	now := spec.Now
	if now == nil {
		now = time.Now
	}
	startedAt := now()

	// Pin the delegates that assume a human, whatever the Spec carried: the denier refuses
	// every gate without parking, and nil Asker/Presenter unregister ask_user and
	// present_document. The tap wraps the caller's sink (nil ⇒ a discard) so a Firing has
	// the EventSink construction requires, the record can relight its context gauge and the
	// Result can carry the answer. Nothing here offers background workflows either (ADR 0089 D1):
	// a Firing has no conversation to go on while one runs, so the roster it runs on — the engine's
	// own, or the composition root's firing set — publishes no `background` on fan_out and no
	// workflow tool, and a fan_out blocks until its workflow ends.
	den := &denier{}
	tap := &eventTap{
		inner:  spec.Config.Events,
		window: spec.Config.Context.MaxContextTokens,
		model:  spec.Config.Model,
		// The record is filed under the bound model until the session seat fails over (noteSwitch).
		recordModel: spec.Config.Model,
		// The scrollback is seeded with the prompt about to be submitted: the engine reports no
		// event for a submission, so the fold cannot learn the run's first line from the stream.
		scrollback: newTranscriptFold(spec.line()),
		isRecipe:   spec.Recipe != nil,
	}
	cfg := spec.Config
	cfg.Approver = den
	cfg.Asker = nil
	cfg.Presenter = nil
	cfg.Events = tap
	// The two lanes the caller armed (Spec.Generation), seeded into the Agent's construction with the
	// caller's routing (the delegation seat and target) — so agent.New arms the sync lane and states
	// the target's far width before it announces the session-started boundary, a `session-started`
	// advise answer rides the run's first request, a gate answers its very first tool call, an advise
	// span reaches its very first tool result and the observe lane reaches the Config's ObserveRunner
	// ahead of the boundary's notice. Only the two lanes are taken from the Spec (seedLanes).
	//
	// A refused lane — from the observe hand-over below or from agent.New's own seed validation
	// (agent.SeedRefusedError) — fails the Firing before its first Step, rather than running without
	// it, and the Agent it would have built is never announced.
	if err := seedLanes(&cfg, spec.Generation); err != nil {
		return Result{}, fmt.Errorf("%s: %w", lanesRefused, err)
	}
	a, err := agent.New(cfg,
		agent.WithDelegationSeat(spec.DelegationSeat),
		agent.WithDelegationTarget(spec.DelegationTarget),
		agent.WithFallbackResolver(spec.Fallback))
	if err != nil {
		if refused := (*agent.SeedRefusedError)(nil); errors.As(err, &refused) {
			return Result{}, fmt.Errorf("%s: %w", lanesRefused, err)
		}
		return Result{}, fmt.Errorf("apogee: construct the firing's agent: %w", err)
	}
	defer func() { _ = a.Close() }()
	// The record this run will be filed under, HELD from here to return (ADR 0022 D7's live-session
	// hold), so `apogee undo <id>` — and any other door that asks Store.Hold first — is refused
	// while the Firing can still write that record's journal. It is taken only now, after the
	// Agent is built from its seed, so a Firing refused at construction leaves no
	// <id>.lock behind; and only when the run has both a Store and a RecordID, so a run that keeps
	// no record takes no hold and touches no disk.
	release, isHeld, err := holdRecord(spec)
	if err != nil {
		return Result{}, fmt.Errorf("apogee: hold the firing's record: %w", err)
	}
	defer func() { _ = release() }()

	// The live Event journal (ADR 0103), opened the moment the record is held and installed in the
	// tap's forward path ahead of the caller's sink, so a watcher sees every Event of the run while
	// the caller's composition — the Event-line encoder outermost (ADR 0075 decision 9) — is left
	// exactly as it was handed in. Its deferred End is registered after the release's, so it runs
	// first: after the final save below and before the hold is released, and the journal never
	// outlives the hold that makes it this run's. The prompt line follows the opening frame at
	// once: the engine reports no event for a submission.
	var live LiveJournal
	if isHeld && spec.Journal != nil {
		if live = spec.Journal(JournalStart{
			RecordID:      spec.RecordID,
			Title:         spec.title(startedAt),
			Workspace:     cfg.WorkspaceDir,
			Model:         cfg.Model,
			ContextWindow: cfg.Context.MaxContextTokens,
		}); live != nil {
			tap.attach(live)
			live.Prompt(spec.line(), false)
			defer live.End()
		}
	}

	// What the workspace context files contributed, read HERE and held: this is session
	// construction, the boundary an interactive session takes the same measure at, and the
	// Agent is idle — ContextFilesReport is an idle-only read, so there is no later point in
	// a Firing where it can be taken. Every Result below carries it, the submit-failure exit
	// included.
	contextFiles := a.ContextFilesReport()

	// This run's own undo store, opened under the id its record will be filed under (ADR 0074) and
	// installed before the first Turn, so every Exchange is imaged and `apogee undo <session-id>`
	// has something to reverse once the run is over. The home comes off the Config the caller
	// composed (ConfigDir) and the flag off the caller's `undo-snapshots:` answer, because an
	// unattended run resolves neither for itself — the whole reason the flag rides the construction
	// surface at all.
	//
	// It never fails the Firing. Every ordinary "no snapshots here" case — the key off, no git, no
	// home, and a Spec that named no RecordID and so has no store to name — already comes back as
	// ADR 0051's in-memory funnel journal with a reason, and the one case OpenJournal reports as an
	// error gets exactly the same answer with the error's own text as that reason.
	//
	// A Spec with no Store never gets that far. Its record is never saved, so a store filed under
	// its RecordID is one nothing can reach — `apogee undo` needs the record, and the sweep takes
	// the nameless store down after a day — and imaging the workspace into it per Exchange would
	// be work spent on a revert that cannot be offered. The RecordID is still minted by the caller
	// (its scratch dir needs it); it simply names no store here.
	journal, reason := undo.New(), snapshot.ReasonNoRecord
	if spec.Store != nil {
		journal, reason = openRecordJournal(ctx, spec, cfg)
	}
	a.SetJournal(journal, reason)

	// The prompt carries the same @file and /skill grammars a chat message does
	// (internal/refs), so a Firing's references resolve in the loop exactly as a session's do.
	in := domain.UserInput{
		Text:     spec.Prompt,
		FileRefs: refs.FileRefs(spec.Prompt),
		SkillIDs: refs.SkillRefs(spec.Prompt, knownSkillID(spec.Config.Skills)),
	}
	// What this Firing is about to put in front of the model at Turn 1, taken HERE — after the
	// construction seed and the journal above, because the orientation block spells the delegation
	// seat and the menu is mode-filtered, and before Submit, because the read is idle-only. Every Result below carries
	// it, the submit-failure exit included.
	contextCost := a.ContextCost()

	if spec.Recipe != nil {
		// The Driver named the recipe itself, so the launch is the Agent's own StartRecipe rather
		// than a message spelled to look like one: an unknown id or an input the text cannot bind
		// is refused HERE, before a byte is sent, where a spelled "/<id>" line would hand the
		// refusal to the model as its opening message. A copy with Background cleared, because a
		// Firing has no background seat and the caller's Spec is not this function's to edit.
		launch := *spec.Recipe
		launch.Background = false
		if _, err := a.StartRecipe(ctx, launch); err != nil {
			return Result{ContextFiles: contextFiles, ContextCost: contextCost},
				fmt.Errorf("apogee: start the firing's recipe: %w", err)
		}
	} else if err := a.Submit(in); err != nil {
		return Result{ContextFiles: contextFiles, ContextCost: contextCost},
			fmt.Errorf("apogee: submit the firing's prompt: %w", err)
	}

	elapsed := func() time.Duration { return now().Sub(startedAt) }
	end, userMsgs, fault := runWithin(ctx, a, spec.Budget, elapsed), 1, ""
	if spec.ContinueCutOff {
		next := continuation{
			agent: a, tap: tap, journal: journal, live: live, budget: spec.Budget, elapsed: elapsed,
		}
		if next.isOwed(ctx, end) {
			var isSubmitted bool
			end, fault, isSubmitted = next.run(ctx, end)
			if isSubmitted {
				userMsgs++
			}
		}
	}
	if fault == "" {
		fault = a.LastFault()
	}
	step, runErr := end.step, end.err
	if runErr == nil && step.Status == domain.StatusCancelled {
		// A cancel is not a loop error, but it IS the reason this Firing has no answer, and
		// an unattended caller has no event stream to learn that from.
		runErr = fmt.Errorf("apogee: the firing was cancelled: %w", context.Cause(ctx))
	}

	res := Result{
		Title:        spec.title(startedAt),
		FinalText:    tap.finalText(),
		CutOff:       tap.isCutOff(),
		Turns:        step.TurnIndex + 1,
		Denied:       den.count(),
		Faulted:      step.Faulted,
		Fault:        fault,
		SubAgents:    tap.subAgentRuns(),
		Usage:        tap.totals(),
		Currency:     spec.Currency,
		ContextFiles: contextFiles,
		ContextCost:  contextCost,
		Turn1Usage:   tap.turn1(),
		Wrote:        a.WroteFiles(),
		UndoNote:     reason,
		Err:          runErr,
		Workflow:     tap.workflowOutcome(),
		BudgetStop:   end.stop,
	}
	if spec.Store == nil {
		return res, runErr
	}

	snap, err := a.Snapshot()
	if err != nil {
		return res, errors.Join(runErr, fmt.Errorf("apogee: snapshot the firing: %w", err))
	}
	finishedAt := now().UTC()
	// The caller's id when it named one — it has already keyed something on it (its scratch
	// dir) — else the mint that has always happened here. Nothing validates its shape: Store.Save
	// refuses an id that cannot name a file inside the store, and that refusal is this function's
	// "save the firing's record" error.
	recordID := spec.RecordID
	if recordID == "" {
		recordID = session.NewID(finishedAt)
	}
	rec := session.Record{
		Meta: session.Meta{
			ID:            recordID,
			Title:         res.Title,
			CreatedAt:     startedAt.UTC(),
			UpdatedAt:     finishedAt,
			Workspace:     cfg.WorkspaceDir,
			Model:         tap.boundModel(),
			ScheduleID:    spec.ScheduleID,
			ScheduleName:  spec.ScheduleName,
			UserMsgs:      userMsgs,
			CtxUsed:       tap.fill(),
			Usage:         sessionUsage(tap.totals()),
			DelegateUsage: delegateTotals(tap.subAgentRuns()),
			Currency:      spec.Currency,
		},
		Session: snap,
		// The run's own scrollback, so an unattended record REPLAYS in /sessions rather than
		// taking ADR 0022's no-scrollback degrade path (transcript.go). A blob that could not be
		// spelled comes back nil and degrades exactly as an older record does — never a failed save.
		Transcript: tap.scrollback.blob(),
	}
	if err := spec.Store.Save(rec); err != nil {
		return res, errors.Join(runErr, fmt.Errorf("apogee: save the firing's record: %w", err))
	}
	res.SessionID = rec.Meta.ID
	return res, runErr
}

// sessionUsage restates a Firing's own accounting in the record's shape. domain.Usage is
// declared with session.Usage's field names and order exactly so this is a struct conversion
// the compiler checks: a counter that moved or was renamed on either side fails to build here
// rather than transposing silently.
func sessionUsage(u Usage) session.Usage {
	return session.Usage(u)
}

// delegateTotals sums the five flat counters of every finished sub-agent run into the single
// figure Meta.DelegateUsage holds. It is the ONE roll-up this package takes, and it is taken
// here rather than left to a caller because an unattended record has no other producer: the
// Firing's caller is a scheduler, not a Driver holding run heads, and the /sessions spend cell
// reads Meta.Usage + Meta.DelegateUsage off the record alone. Per-run detail is not lost by
// summing — Result.SubAgents still carries it, entry by entry, to a caller that wants it.
// A Firing that delegated nothing sums to the zero Usage, which omitzero keeps out of the JSON.
func delegateTotals(runs []SubAgentUsage) session.Usage {
	readings := make([]Usage, 0, len(runs))
	for _, r := range runs {
		readings = append(readings, r.Usage)
	}
	return sessionUsage(domain.Sum(readings...))
}

// knownSkillID is the catalog membership test refs.SkillSpans needs to tell a skill token
// apart from prose — the Firing's counterpart to the TUI's own, built off the SAME resolver the
// loop will inject the body through, so a token this test accepts is a token the loop can
// resolve. A nil resolver returns nil, which SkillSpans reads as "no catalog is wired": no "/"
// token is a reference then, and the prompt travels exactly as it did before this seam existed.
// A prompt that OPENS with a recipe skill's token launches that recipe engine-side on the
// Firing's first Step, exactly as a session's message does (internal/agent recipe.go); with no
// Asker, a required input the prompt leaves unbound is reported as `missing input: <name>` in the
// result lines' place and no workflow runs.
func knownSkillID(r domain.SkillResolver) func(string) bool {
	if r == nil {
		return nil
	}
	return func(id string) bool { return len(r.ResolveSkills([]string{id})) == 1 }
}

// title is the record's title for this Firing: the Spec's own when set, else the Schedule
// form "<name> — <HH:MM>", else the first-prompt heuristic.
//
// Now is an injectable seam, so the instant handed in carries whatever zone a Driver's clock
// is located in — the Scheduler's own is UTC-located under test. Which zone a derived title is
// SPELLED in is therefore a decision each derived form makes FOR ITSELF, on its own line below,
// never by inheriting the neighbour's: the two forms serve different callers (a Schedule's
// Firing vs. any Once), so a future change to one must not silently move the other. They happen
// to agree on local today; they agree by two stated choices, not by one shared conversion. The
// stamps beside the title (Meta.CreatedAt / UpdatedAt) stay UTC, untouched by either.
func (s Spec) title(now time.Time) string {
	if s.Title != "" {
		return s.Title
	}
	if s.ScheduleName != "" {
		// The Schedule form is LOCAL: a human reads a schedule's runs against the same wall clock
		// they set the schedule by, and the record's stamps carry the UTC truth beside it.
		return s.ScheduleName + " — " + now.Local().Format("15:04")
	}
	// The generic Once fallback is LOCAL as well, by its own reasoning: its dated label is read in
	// /sessions by the person who ran it, and "which day was that?" is their day, not the day the
	// caller's clock happened to be located in. title.Derive formats what it is given and never
	// relocates it, so this line is the whole of the zone choice for this path. Its cap is the
	// browser's own, so a Firing's row is no wider than any other session's.
	return title.Derive(s.line(), title.MaxRunes, now.Local())
}

// line is the user line this Firing opens with: the Prompt, or — for a recipe launch — the
// "/<id> <text>" line the Agent's StartRecipe submits, so the record's title and its replayed
// scrollback read the launch as a session that typed it would.
func (s Spec) line() string {
	if s.Recipe == nil {
		return s.Prompt
	}
	return s.Recipe.Line()
}

// denier is a Firing's Approver: it refuses every gated action immediately and counts the
// refusal. The engine records the refusal itself — it emits an ApprovalEvent carrying the
// request (with the human-facing reason the ladder computed) and this deny verdict — so the
// reason is on the record without this type inventing a channel for it. Refusing rather
// than blocking is the whole point: a Firing has nobody to ask, so a gate must FAIL, never
// park (the headless-Asker pattern, the glossary → Ask).
//
// The mutex is defensive rather than load-bearing: the engine consults the Approver
// synchronously on the goroutine driving the loop, and count() runs after that goroutine
// has returned, but the counter is cheap to make safe for any caller that drives Once
// differently.
type denier struct {
	mu sync.Mutex
	n  int
}

// Approve refuses the call and counts it.
func (d *denier) Approve(context.Context, domain.ApprovalRequest) (domain.ApprovalDecision, error) {
	d.mu.Lock()
	d.n++
	d.mu.Unlock()
	return domain.ApprovalDeny, nil
}

// count reports how many gated actions were refused.
func (d *denier) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.n
}

// eventTap is the EventSink Once installs: it forwards every Event to the caller's sink
// (nil ⇒ discarded, so a Firing needs no observer to satisfy Config.Events) and catches the
// facts the Result cannot recover once the run is over — the latest top-level UsageEvent's
// token total and cumulative totals, the latest top-level MessageEvent's text, and the final
// token total and cumulative totals of each SUB-AGENT run.
//
// The cumulative halves ride along the readings they accompany, on the same keying and the
// same latest-wins rule (noteUsage states how the two differ where they differ): the top-level
// one becomes Result.Usage, each run's own lands on its Result.SubAgents entry.
//
// The top-level total becomes the record's CtxUsed, so a resumed Firing relights the context
// gauge exactly as an interactive session does; the text becomes Result.FinalText, the
// Firing's answer. Neither is read back off the snapshot: the fill is not in the snapshot at
// all, and the answer must reach an UNPERSISTED run's Result too (there is no snapshot on
// that path). Both cost one type assertion to catch in flight.
//
// Those first two readings stay top-level only (Depth == 0): a sub-agent's usage fills a
// window of its own rather than its parent's, and a sub-agent's message is reported back to
// its parent, never to the Firing's caller. The third reading is the deeper half of that same
// fact, not an exception to it — a delegated run's fill is real, is nobody else's, and dies
// with the child Agent unless it is caught here. So the tap BRACKETS each run BY ITS RUN ID: the
// delegating sub_agent ToolCallEvent opens a bracket under the run id it spawns (SpawnRunID), the
// child's usage — stamped with that same id as its own (domain.EventBase.RunID) — updates it, a
// SubAgentNamedEvent stamped the same way names it (ADR 0068), and the tool result answering that
// run (the same SpawnRunID) closes the bracket into Result.SubAgents. A fan_out call spawns one
// child per item under ONE call (ADR 0087), so its ToolCallEvent is noted rather than bracketed,
// and each item child is bracketed by its own lifecycle phases under its own run id.
//
// The run id is what makes the bracketing survive CONCURRENT delegation (ADR 0039): siblings
// spawned by one reply share a depth, so a depth-keyed bracket would braid their fills together
// and report whichever landed last as both — and they can share a call id too, which is the
// model's or the server's to choose. The engine mints the run id, so no two delegations share
// one: nothing accrues across runs — a nested run's fill never lands on the run that spawned it,
// and a reading with no matching bracket is dropped. A stream that carries no run ids — one from
// before they existed, a hand-built one — is bracketed by the (depth, spawning call id) pair it
// always was ([runKey]).
type eventTap struct {
	// inner is the sink every Event is forwarded to: the caller's, or the live journal wrapping it
	// once attach has run. Guarded by mu.
	inner domain.EventSink
	// window is the Firing's context window, the FALLBACK stamped onto a finished run's reading
	// when the run's own readings named none: an unrouted sub-agent inherits the parent's Config
	// verbatim, so its limit IS this number, while a routed one (ADR 0045) reports its own.
	window int
	// model is the Firing's own bound model — the yardstick a child's model is measured
	// against, never a value reported on its own. It is what makes SubAgentUsage.Model mean
	// "different from the session's" rather than "whatever this run used".
	model string
	// recordModel is the model the saved record names (Meta.Model): the Firing's bound model until
	// the SESSION seat fails over to a Server fallback (ADR 0105), then the fallback's — the model
	// the run finished on. Only a "session" switch moves it, whichever agent on that seat hit the
	// fault (an unrouted child moves the session seat too); a "sub-agents" switch moves a routed
	// seat the record does not name. It is held apart from model on purpose: model stays the
	// yardstick SubAgentUsage.Model is measured against. A resume reads neither — it starts on the
	// configured primary (ADR 0028 D5). Guarded by mu.
	recordModel string
	// scrollback is the Firing's own transcript fold — the entries the saved record replays from
	// (transcript.go). It carries its own lock, so nothing here takes the tap's for it.
	scrollback *transcriptFold

	mu    sync.Mutex
	total int
	// usage is the top-level agent's latest cumulative reading — its running totals for the
	// whole Firing, which become Result.Usage.
	usage Usage
	// final is the latest top-level message's text and finish the reason it ended; carried is the
	// cut-off reply a continuation goes on from (carryCutReply), empty when none ran.
	final   string
	finish  domain.FinishReason
	carried string
	// firstCall is the top-level agent's FIRST non-maintenance reading at Turn 0 — the server's own
	// per-call figures for the run's first call, which become Result.Turn1Usage. Calls is 1 once a
	// reading has landed, and it is the latch: a Turn-0 retry that reported again does not
	// overwrite it.
	firstCall Usage
	// open holds the in-flight sub-agent runs, keyed by the run each delegating call spawned
	// ([runKey]); runs is the finished ones in finish order.
	open map[runKey]*openSubAgent
	runs []SubAgentUsage
	// isRecipe is set when the Firing launched a recipe (Spec.Recipe): only then is the first
	// top-level Workflow the one workflow tracks.
	isRecipe bool
	// workflow is the recipe Workflow's outcome so far (Result.Workflow).
	workflow WorkflowOutcome
	// fanOuts holds the fan_out calls in flight, keyed by the depth and call id their item
	// children are stamped with, each with the brief's first line those children run under. A
	// fan_out spawns many children under one call, so its ToolCallEvent names no run: each item
	// child's bracket opens on its own started phase and closes on its finished one
	// ([eventTap.noteItemPhase]).
	fanOuts map[runKey]string
}

// openSubAgent is one sub-agent run in flight: the task it was given, the optional name it carries
// (the one its call gave, or the one generated for it mid-run — SubAgentUsage.Name), the latest fill
// its own Turns have reported, the model and window those readings came from, and its latest
// cumulative reading. The run it is is the map key it is filed under ([runKey]), not a member — one
// run, one identity.
//
// model is held RAW and measured against the Firing's only when the run closes: the "is it worth
// saying" question belongs to the reading that gets filed (SubAgentUsage.Model), not to every
// event that updates one. window is held on the same terms and resolved against the Firing's at
// the same moment, though as a fallback rather than a yardstick (SubAgentUsage.Limit).
type openSubAgent struct {
	task   string
	name   string
	used   int
	model  string
	window int
	usage  Usage
	// item marks a fan_out item child's run, which its finished phase closes: no tool result
	// answers one child of a fan_out.
	item bool
}

// Emit records a top-level usage total and answer, tracks the sub-agent runs that pass
// through, folds the event into the Firing's scrollback, and forwards the event unchanged.
func (t *eventTap) Emit(e domain.Event) {
	// The scrollback fold runs beside the extraction below rather than inside it: the two read the
	// same stream for different reasons — one accumulates readings, the other a sequence — and a
	// fold folded into the switch would have to grow a case for every variant either one wants.
	if t.scrollback != nil {
		t.scrollback.fold(e)
	}
	switch ev := e.(type) {
	case domain.UsageEvent:
		t.noteUsage(ev)
	case domain.MessageEvent:
		if ev.Depth != 0 {
			break
		}
		t.mu.Lock()
		t.final, t.finish = ev.Text, ev.FinishReason
		t.mu.Unlock()
	case domain.ToolCallEvent:
		switch ev.Call.Tool {
		case tools.SubAgentToolName:
			t.openSubAgentRun(ev)
		case tools.FanOutToolName:
			t.openFanOut(ev)
		}
	case domain.SubAgentNamedEvent:
		t.nameSubAgentRun(ev.EventBase, ev.Name)
	case domain.SubAgentPhaseEvent:
		t.noteItemPhase(ev)
	case domain.WorkflowPhaseEvent:
		t.noteWorkflowPhase(ev)
	case domain.UpstreamSwitchedEvent:
		t.noteSwitch(ev)
	case domain.ToolResultEvent:
		// The run the result answers is what identifies it as the delegation's: only the result
		// closing the run that opened the bracket closes it.
		t.closeSubAgentRun(ev)
		t.closeFanOut(ev)
	}
	t.mu.Lock()
	inner := t.inner
	t.mu.Unlock()
	if inner != nil {
		inner.Emit(e)
	}
}

// noteSwitch moves the record's model onto the fallback a SESSION seat switched to ([eventTap.recordModel]).
// The seat is read off the event, never its depth: an unrouted sub-agent that hit the fault moved the
// session's seat, and a routed Sub-agents seat's switch leaves the record's model where it was. A
// switch that named no model leaves it too — the record keeps the last model it knew.
func (t *eventTap) noteSwitch(ev domain.UpstreamSwitchedEvent) {
	if ev.Seat != domain.UpstreamSeatSession || ev.ToModel == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.recordModel = ev.ToModel
}

// boundModel is the model the saved record names: the bound one, or the fallback's after a session
// seat switch ([eventTap.noteSwitch]).
func (t *eventTap) boundModel() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.recordModel
}

// attach puts the Firing's live Event journal in the tap's forward path, ahead of the caller's
// sink: every Event reaches the journal first, which forwards it on unmerged (LiveJournal.Wrap).
// It takes the tap's lock because the Agent is already built and Emit reads inner under it.
func (t *eventTap) attach(live LiveJournal) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.inner = live.Wrap(t.inner)
}

// noteWorkflowPhase folds one workflow_phase event into the recipe Workflow's outcome. The
// recipe runs on the Firing's first Step, before the model is asked anything, so the first
// top-level Workflow to start is the recipe's; a fan_out the model calls later starts another,
// which this ignores. A background Workflow never runs in a Firing (ADR 0089 D1), and an event from
// one is skipped all the same. The item counts come from the end phase's Tally alone — the one
// the model's note on the Workflow reports — never from the item_finished events, which a verify
// or merge receipt and every earlier round also emit; an end phase without a Tally (a failed one)
// leaves them as they were.
func (t *eventTap) noteWorkflowPhase(ev domain.WorkflowPhaseEvent) {
	if !t.isRecipe || ev.Depth != 0 || ev.Background {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.workflow.ID == "" && ev.Phase == domain.WorkflowStarted {
		t.workflow.ID = ev.Workflow
	}
	if t.workflow.ID == "" || ev.Workflow != t.workflow.ID {
		return
	}
	switch ev.Phase {
	case domain.WorkflowFinished, domain.WorkflowStopped, domain.WorkflowFailed:
		t.workflow.End = ev.Phase
		if ev.Tally != nil {
			t.workflow.Items = ev.Tally.OK + ev.Tally.Partial + ev.Tally.Blocked
			t.workflow.Blocked = ev.Tally.Blocked
		}
	}
}

// workflowOutcome is the recipe Workflow's outcome as the tap last saw it (Result.Workflow).
func (t *eventTap) workflowOutcome() WorkflowOutcome {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.workflow
}

// noteUsage files one accounting event under the agent that reported it: the Firing's own at
// depth 0, else the sub-agent run the event names (RunID, or on a stream without run ids the
// delegating call that spawned the reporting agent — [eventTap.bracketFor]). An event with no
// run to belong to is dropped.
//
// TWO readings travel on one event and they fold on different rules. The FILL is the Turn's
// restatement of the whole window, so the latest one wins (a Turn restates rather than adds)
// and a Maintenance event must not touch it: that event is the Compaction call, whose prompt
// counts describe the summarizer's own request and not the conversation (domain.UsageEvent).
// The CUMULATIVE totals are the emitting agent's running counters, already summed by the
// engine, so the latest event wins there too — and a Maintenance event DOES carry them, which
// is exactly what keeps a Firing's totals honest across a fold.
//
// Each reading is taken only when it says something: a zero fill is the absence of a fill and
// a reading that counted no call is the absence of accounting (a pre-feature event stream, an
// Upstream that reports no usage), so neither overwrites what an earlier event established —
// the totals' half of that rule is Usage.Adopt.
func (t *eventTap) noteUsage(ev domain.UsageEvent) {
	// Prefer the server's total; fall back to prompt+completion when it omits the sum (the same
	// degrade the interactive gauge applies).
	fill := ev.TotalTokens
	if fill == 0 {
		fill = ev.PromptTokens + ev.CompletionTokens
	}
	countsFill := fill > 0 && !ev.Maintenance
	cumulative := ev.Cumulative

	t.mu.Lock()
	defer t.mu.Unlock()
	if ev.Depth == 0 {
		if countsFill {
			t.total = fill
		}
		t.usage.Adopt(cumulative)
		t.noteTurn1(ev)
		return
	}
	_, run := t.bracketFor(ev.RunID, ev.Depth, ev.CallID)
	if run == nil {
		return
	}
	if countsFill {
		run.used = fill
	}
	// The model travels with the reading and is taken whenever the event names one, fill or no
	// fill: a child that only ever reported a maintenance reading still ran on the model it ran
	// on, and an event from an agent bound before its heartbeat names none and leaves the last
	// answer standing rather than blanking it.
	if ev.Model != "" {
		run.model = ev.Model
	}
	// The window rides the reading for the same reason and is taken on the same terms: a routed
	// child fills the Delegation target's window (ADR 0045), and a reading that names none leaves
	// the last answer standing rather than dropping the run back onto the Firing's.
	if ev.ContextWindow > 0 {
		run.window = ev.ContextWindow
	}
	run.usage.Adopt(cumulative)
}

// noteTurn1 latches the Firing's first Turn-1 reading: a Depth-0 event at Turn index 0 that is
// not a Maintenance call, taken from the event's OWN per-call fields — PromptTokens and
// CachedPromptTokens — and never from Cumulative, so a predictive fold the engine ran ahead of
// the first reply cannot leak the summarizer's prompt into the figure. A reading that counted no
// prompt is the absence of accounting and latches nothing; the first one that did stands for the
// run. The caller holds t.mu.
func (t *eventTap) noteTurn1(ev domain.UsageEvent) {
	if t.firstCall.Calls > 0 || ev.Turn != 0 || ev.Maintenance || ev.PromptTokens <= 0 {
		return
	}
	t.firstCall = Usage{
		Calls:              1,
		PromptTokens:       ev.PromptTokens,
		CachedPromptTokens: ev.CachedPromptTokens,
		CompletionTokens:   ev.CompletionTokens,
		TotalTokens:        ev.TotalTokens,
		CostMicros:         ev.CostMicros,
	}
	if ev.Priced {
		t.firstCall.PricedCalls = 1
	} else {
		t.firstCall.UnpricedCalls = 1
	}
}

// openSubAgentRun starts the bracket for the run ev is delegating, filed under the run id it
// spawns — the identity the spawned agent will stamp on every event it emits — or, on a stream
// without run ids, under the child's depth and the call's own id. A second delegation opens a
// bracket of its own, whether it starts after the first one closed or beside it, and whether or
// not its call id repeats the first one's.
func (t *eventTap) openSubAgentRun(ev domain.ToolCallEvent) {
	call := ev.Call
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.open == nil {
		t.open = make(map[runKey]*openSubAgent)
	}
	t.open[spawnedRun(ev.SpawnRunID, ev.Depth+1, call.ID)] = &openSubAgent{
		task: firstTaskLine(call.Arguments),
		name: delegationName(call.Arguments),
	}
}

// nameSubAgentRun records the name the out-of-band naming call generated for a delegation the model
// left unnamed (domain.SubAgentNamedEvent, ADR 0068), on the run that call opened. It is the second
// and last event that feeds SubAgentUsage.Name, and it arrives WHILE the run is open — the naming
// call is bounded by the child's lifetime — so the reading filed at close carries it.
//
// The name is taken as it comes, without a "was one already given" test, because the engine emits
// this event only for a delegation whose own call named nothing: a name the model gave always wins
// by never being contested. What IS refused is an empty name, which would replace a usable label
// with nothing, and a name for a run that opened no bracket — a rename for a run this tap never
// saw, or one that has already closed, which is the same drop every unbracketed reading takes.
// base is the child run's own stamp, the one every event it emits carries.
func (t *eventTap) nameSubAgentRun(base domain.EventBase, name string) {
	if name == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	_, run := t.bracketFor(base.RunID, base.Depth, base.CallID)
	if run == nil {
		return
	}
	run.name = name
}

// closeSubAgentRun finishes the run ev answers, appending its reading in finish order. A result
// for any OTHER call — a plain tool the same Turn ran, even under a call id a delegation also
// carries, or a leaf tool the child itself ran — names no spawned run, matches no bracket and
// leaves them all alone, and a run that reported no usage at all is dropped: a zero fill is the
// absence of a reading, not a reading of zero.
func (t *eventTap) closeSubAgentRun(ev domain.ToolResultEvent) {
	t.mu.Lock()
	defer t.mu.Unlock()
	key, run := t.bracketFor(ev.SpawnRunID, ev.Depth+1, ev.Result.CallID)
	if run == nil {
		return
	}
	t.fileRun(key, run)
}

// openFanOut notes a fan_out call in flight, so the started phases of the item children it spawns
// open brackets of their own (ADR 0087): each child is one run, filed under its own run id.
func (t *eventTap) openFanOut(ev domain.ToolCallEvent) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.fanOuts == nil {
		t.fanOuts = make(map[runKey]string)
	}
	t.fanOuts[spawnedRun("", ev.Depth+1, ev.Call.ID)] = firstTaskLine(ev.Call.Arguments)
}

// closeFanOut forgets the fan_out call ev answers; a result for any other call leaves the noted
// calls alone.
func (t *eventTap) closeFanOut(ev domain.ToolResultEvent) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.fanOuts, spawnedRun("", ev.Depth+1, ev.Result.CallID))
}

// noteItemPhase brackets one fan_out item child by its lifecycle phases: the started phase of a
// child spawned under a noted fan_out call opens a bracket under the child's run id, carrying the
// call's brief, and that child's finished phase files it. A sub_agent child's phases are left
// alone — its call and result bracket it.
func (t *eventTap) noteItemPhase(ev domain.SubAgentPhaseEvent) {
	if ev.RunID == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	key := runKey{id: ev.RunID}
	switch ev.Phase {
	case domain.SubAgentStarted:
		task, ok := t.fanOuts[spawnedRun("", ev.Depth, ev.CallID)]
		if !ok {
			return
		}
		if t.open == nil {
			t.open = make(map[runKey]*openSubAgent)
		}
		t.open[key] = &openSubAgent{task: task, item: true}
	case domain.SubAgentFinished:
		if run := t.open[key]; run != nil && run.item {
			t.fileRun(key, run)
		}
	}
}

// fileRun closes the open run under key, appending its reading in finish order; a run that
// reported no usage at all is dropped. The caller holds t.mu.
func (t *eventTap) fileRun(key runKey, run *openSubAgent) {
	delete(t.open, key)
	if run.used <= 0 {
		return
	}
	t.runs = append(t.runs, SubAgentUsage{
		Used:  run.used,
		Limit: runWindow(run.window, t.window),
		Task:  run.task,
		Name:  run.name,
		Model: differingModel(run.model, t.model),
		Usage: run.usage,
	})
}

// runKey is the identity an open bracket is filed under: the run id where the stream carries one,
// and the (depth, spawning call id) pair where it does not — the child's depth, so a nested run
// reusing its parent's call id still brackets apart from it. A key holds one half or the other,
// never both, so a run-id key never equals a legacy one. The rule is the one the record's pairing
// follows ([answers]) and the TUI's runRef: the run id decides wherever it is present.
type runKey struct {
	id    string
	depth int
	spawn string
}

// spawnedRun is the key of the run a delegation spawns, named from the parent's side: by its
// run id (the call's or result's SpawnRunID) where it has one, else by the child's depth and the
// delegating call's id.
func spawnedRun(runID string, depth int, callID string) runKey {
	if runID != "" {
		return runKey{id: runID}
	}
	return runKey{depth: depth, spawn: callID}
}

// bracketFor finds the open run the given identity names, and the key it is filed under. The run
// id is tried first; the (depth, call id) pair is the fallback for a bracket opened without one —
// the SpawnRunID compared only where both sides carry one, as [answers] compares it — and it can
// match only such a bracket, since a bracket opened with a run id is filed under that id alone. The
// caller holds t.mu.
func (t *eventTap) bracketFor(runID string, depth int, callID string) (runKey, *openSubAgent) {
	if runID != "" {
		key := runKey{id: runID}
		if run := t.open[key]; run != nil {
			return key, run
		}
	}
	key := spawnedRun("", depth, callID)
	return key, t.open[key]
}

// differingModel answers SubAgentUsage.Model: the child's model when it is not the Firing's, and
// "" when it is (or when either side is unknown, which is a question no reading can answer). It is
// the one place the "worth saying" rule lives on this Driver, so a surface never has to hold the
// session's model to decide whether a child's is news.
func differingModel(child, firing string) string {
	if child == "" || child == firing {
		return ""
	}
	return child
}

// runWindow answers SubAgentUsage.Limit: the window the child's own readings named — the Delegation
// target's for a routed run (ADR 0045) — and the Firing's where they named none. It is the fill's
// counterpart to differingModel above and inverts its rule on purpose: a model the reading does not
// name is nothing to say, while a window it does not name is the Firing's own, an unrouted child
// inheriting the parent's Config verbatim.
func runWindow(child, firing int) int {
	if child > 0 {
		return child
	}
	return firing
}

// firstTaskLine reads the sub_agent call's task argument and returns its first line, "" when
// the arguments are malformed or name no task. It is the gist the TUI puts on a delegation's
// branch row; the JSON decode is this package's, the first-line rule is sanitize.FirstLine's.
func firstTaskLine(args json.RawMessage) string {
	var decoded struct {
		Task string `json:"task"`
	}
	if err := json.Unmarshal(args, &decoded); err != nil {
		return ""
	}
	return sanitize.FirstLine(decoded.Task)
}

// delegationName reads the sub_agent call's OPTIONAL name argument and normalises it the way the
// recursion point does (sanitize.FirstLine, the one rule both apply): "" when the arguments are
// malformed or name none, which is the delegation-is-unnamed signal every surface reads as "fall
// back to the task". It sits beside firstTaskLine and shares its shape — the JSON decode here, the
// first-line rule below.
func delegationName(args json.RawMessage) string {
	var decoded struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(args, &decoded); err != nil {
		return ""
	}
	return sanitize.FirstLine(decoded.Name)
}

// subAgentRuns reports the runs that finished with a reading, in finish order; nil when the
// Firing delegated nothing (or nothing it delegated reported usage).
func (t *eventTap) subAgentRuns() []SubAgentUsage {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.runs) == 0 {
		return nil
	}
	return append([]SubAgentUsage(nil), t.runs...)
}

// totals reports the Firing's own cumulative accounting — the latest reading its TOP-LEVEL
// agent stamped, Compaction folds included — zero throughout when nothing accounted for it.
func (t *eventTap) totals() Usage {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.usage
}

// turn1 reports the Firing's first Turn-1 reading (noteTurn1) — zero throughout, Calls
// included, when the run never reached its first call or the Upstream reported no usage.
func (t *eventTap) turn1() Usage {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.firstCall
}

// fill reports the last observed context fill, 0 when the Upstream reported no usage.
func (t *eventTap) fill() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.total
}

// finalText reports the last observed top-level assistant message, joined to the cut-off reply it
// continues when there is one; "" when the run produced none.
func (t *eventTap) finalText() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return joinReplies(t.carried, t.final)
}

// isCutOff reports whether the last observed top-level assistant message ended at the output cap.
func (t *eventTap) isCutOff() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.finish == domain.FinishLength
}

// carryCutReply sets the cut-off reply aside as the first part of the answer its continuation
// completes. The finish reason stays until the continuation's own message replaces it, so a
// continuation that ends without one leaves the run cut off.
func (t *eventTap) carryCutReply() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.carried, t.final = t.final, ""
}
