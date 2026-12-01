package tui

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/heartbeat"
	"github.com/airiclenz/apogee/internal/schedule"
	"github.com/airiclenz/apogee/internal/session"
	"github.com/airiclenz/apogee/internal/testtime"
	"github.com/airiclenz/apogee/internal/undo"
	"github.com/airiclenz/apogee/internal/workflow"
)

// ----------------------------------------------------------------------------
// The watch sweep: no command and no picker reaches a host while watching
// ----------------------------------------------------------------------------
//
// TestWatchReachesNoHostThroughAnyCommandOrPicker drives every row of the two tables a verb and a
// picker kind are registered in (commandSpecs, pickerOfferings) over a watch whose nine host seams
// record every call into one log, so a row added to either table is swept the day it lands. A reach
// it finds is a defect in a door that should have asked [Model.watchRefusal]: it is fixed there,
// never allow-listed here.

// sweepRowReads are the seam calls the sweep does not count: the reads a pane or a menu makes to
// list its own rows, asked on every draw before any accept can refuse (pickerKey). A picker standing
// open over a watch cannot help asking them, so a strict log could never be empty for it. Each is a
// read of the host's own list, never an act on the engine, the session or the host.
var sweepRowReads = map[string]string{
	"ServerHost.List":        "the /server picker lists its rows from it on every draw (serverRows)",
	"ServerHost.Acts":        "the server verbs and the footer ask what the host can do before offering it",
	"DelegationHost.Targets": "the /sub-agents-server picker lists its rows from it on every draw",
	"Scheduler.List":         "the /schedule-stop picker lists the live Schedules from it on every draw",
	"LauncherHost.Enabled":   "/model asks whether a launcher answers before it picks the pane to open",
	"LauncherHost.Acts":      "the launcher's members are asked before a verb is offered",
	"SettingsHost.Rows":      "the settings pane lists its rows from it on every draw",
}

// sweepArgLines is the argument line each takesArgs verb also sends, after its bare form. A
// takesArgs row with no entry fails the sweep by name, so a new one cannot slip through bare.
// /panel carries three: its two width forms, the one writing form a watch runs, and a show mode,
// which stays refused.
var sweepArgLines = map[string][]string{
	"bg":                {"/audit src"},
	"color-scheme":      {"dark"},
	"confine":           {"off"},
	"model":             {"other-model"},
	panelVerb:           {"width 40", "width reset", "off"},
	"redo":              {"confirm"},
	"rename":            {"a new title"},
	"schedule":          {"check the build"},
	"server":            {"other"},
	"skills":            {"export review"},
	"sub-agents-server": {"other"},
	"undo":              {"confirm"},
}

// sweepPanelWidthWrites are the two /panel lines that write, and the one seam call each may log:
// the viewer's own layout, never the watched session's (isWatchPanelWidth).
var sweepPanelWidthWrites = map[string]string{
	"/panel width 40":    "SettingsHost.Write " + domain.UIKeySidePanelWidth,
	"/panel width reset": "SettingsHost.Reset " + domain.UIKeySidePanelWidth,
}

// sweepOutcome is what an act may do while watching.
type sweepOutcome int

const (
	sweepRefused sweepOutcome = iota // flashed watchRefusal()'s string, the draft left as typed
	sweepRan                         // a view-only verb ran: no refusal, the line consumed
	sweepSpliced                     // the dropdown spliced a takesArgs verb: the draft holds `/verb `, nothing ran
)

// sweepAct is one act of the sweep, held until every act's Cmds have run: its name, its log, what it
// is allowed to log, and the channel its Cmds close when they have all returned.
type sweepAct struct {
	name    string
	log     *seamLog
	allowed []string
	done    <-chan struct{}
}

func TestWatchReachesNoHostThroughAnyCommandOrPicker(t *testing.T) {
	t.Parallel()
	var acts []sweepAct
	// record checks what the act did to the Model now, and holds its Cmds to be judged once they have
	// all run.
	record := func(name string, f *sweepFixture, m Model, cmd tea.Cmd, want sweepOutcome, draft string, allowed ...string) {
		t.Helper()
		refusal, _ := f.watching.watchRefusal()
		switch want {
		case sweepRefused:
			if m.flash != refusal || m.input.Value() != draft {
				t.Errorf("%s: flash %q, draft %q; want watchRefusal()'s %q and the draft %q kept", name, m.flash, m.input.Value(), refusal, draft)
			}
		case sweepRan:
			if m.flash == refusal || m.input.Value() != "" {
				t.Errorf("%s: flash %q, draft %q; want a view-only verb that ran — no refusal, the line consumed", name, m.flash, m.input.Value())
			}
		case sweepSpliced:
			if m.flash != "" || m.input.Value() != draft {
				t.Errorf("%s: flash %q, draft %q; want the dropdown's splice %q and nothing run", name, m.flash, m.input.Value(), draft)
			}
		}
		acts = append(acts, sweepAct{name: name, log: f.log, allowed: allowed, done: runSweepCmd(cmd)})
	}

	for _, spec := range commandSpecs {
		verb := "/" + spec.name
		lines, hasLines := sweepArgLines[spec.name]
		if spec.takesArgs && !hasLines {
			t.Errorf("/%s takes arguments and sweepArgLines names no line for it — add one", spec.name)
		}
		sent := []string{verb}
		for _, args := range lines {
			sent = append(sent, verb+" "+args)
		}
		for _, running := range []bool{false, true} {
			phase := map[bool]string{false: "idle", true: "running"}[running]
			for _, line := range sent {
				f := newSweepFixture(t, running)
				name := fmt.Sprintf("%s sent while %s", line, phase)
				m, cmd, ok := sweepStep(t, name, f, sendLineModel(f.watching, line), keyEnter())
				if !ok {
					continue
				}
				want, allowed := sweepLineOutcome(f.watching, line)
				record(name, f, m, cmd, want, line, allowed...)
			}

			f := newSweepFixture(t, running)
			m := typeText(t, f.watching, verb)
			m, ok := selectDropdownRow(m, spec.name)
			if !ok {
				t.Errorf("%s: the dropdown over %q offers no /%s row while %s", verb, verb, spec.name, phase)
				continue
			}
			f.log.reset()
			name := fmt.Sprintf("%s accepted from the dropdown while %s", verb, phase)
			m, cmd, ok := sweepStep(t, name, f, m, keyTab())
			if !ok {
				continue
			}
			want, draft := sweepRefused, verb
			switch {
			case spec.takesArgs && !spec.runsBareAtAccept:
				// The splice leaves the verb and the separator its arguments follow.
				want, draft = sweepSpliced, verb+" "
			case watchVerbs[spec.name]:
				want = sweepRan
			}
			record(name, f, m, cmd, want, draft)
		}
	}

	kinds := make([]pickerKind, 0, len(pickerOfferings))
	for kind := range pickerOfferings {
		kinds = append(kinds, kind)
	}
	slices.Sort(kinds)
	for _, kind := range kinds {
		f := newSweepFixture(t, false)
		m := f.watching
		m.picker = picker{open: true, kind: kind}
		seatPickerRow(&m)
		name := fmt.Sprintf("⏎ on picker kind %d (%s)", kind, pickerOfferings[kind].title(m))
		if rows := m.pickerOfferingRows(); len(rows) == 0 {
			t.Errorf("%s: no row seated — an empty list swallows ⏎ with no flash and proves nothing", name)
			continue
		}
		f.log.reset()
		m, cmd, ok := sweepStep(t, name, f, m, keyEnter())
		if !ok {
			continue
		}
		refusal, _ := f.watching.watchRefusal()
		if m.flash != refusal || !m.picker.open {
			t.Errorf("%s: flash %q, picker open %v; want watchRefusal()'s %q and the overlay up", name, m.flash, m.picker.open, refusal)
		}
		acts = append(acts, sweepAct{name: name, log: f.log, done: runSweepCmd(cmd)})
	}

	deadline := time.After(testtime.Budget(30 * time.Second))
	for _, act := range acts {
		select {
		case <-act.done:
		case <-deadline:
			t.Fatalf("%s: its Cmds were still running after the budget — one of them parks", act.name)
		}
		if got := act.log.acts(); !slices.Equal(got, act.allowed) {
			t.Errorf("%s reached a host while watching: logged %q; want %q", act.name, got, act.allowed)
		}
	}
}

// sweepStep folds msg into m as stepCmd does, and turns a panic into the act's failure by name, with
// whatever the act logged before it: one act that crashes must not hide what the others reach.
func sweepStep(t *testing.T, name string, f *sweepFixture, m Model, msg tea.Msg) (next Model, cmd tea.Cmd, ok bool) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("%s panicked: %v; logged %q before it", name, r, f.log.acts())
			ok = false
		}
	}()
	next, cmd = stepCmd(t, m, msg)
	return next, cmd, true
}

// sweepLineOutcome is what a typed line may do while watching, and what it may log: a view-only verb
// runs, a /panel width line runs and logs its one write, and every other line is refused.
func sweepLineOutcome(watching Model, line string) (sweepOutcome, []string) {
	if write, ok := sweepPanelWidthWrites[line]; ok {
		return sweepRan, []string{write}
	}
	parsed := parseInput(line, func(string) bool { return false })
	if watching.watchRefuses(parsed) {
		return sweepRefused, nil
	}
	return sweepRan, nil
}

// sendLineModel is m with line typed into the box, ready for its ⏎.
func sendLineModel(m Model, line string) Model {
	m.input.SetValue(line)
	return m
}

// selectDropdownRow highlights the "/" menu's row for verb; ok is false when the menu is closed or
// does not offer it.
func selectDropdownRow(m Model, verb string) (Model, bool) {
	if !m.dropdownOpen() {
		return m, false
	}
	for i, it := range m.autocomplete.items {
		if !it.skill && it.value == verb {
			m.autocomplete.selected = i
			return m, true
		}
	}
	return m, false
}

// seatPickerRow seats the one row each picker kind needs before ⏎ can reach acceptPicker. Most kinds
// list a fixed offering or one the fixture's seams answer; these hold their rows on the overlay or on
// the Model.
func seatPickerRow(m *Model) {
	m.hb.models = []heartbeat.ModelSummary{{ID: "other-model", ContextWindow: 8192}}
	m.picker.profiles = []LaunchProfileChoice{{Name: "fast"}}
	m.picker.migration = []string{"local"}
	m.picker.adoption = []domain.Proposal{{Kind: domain.ProposalReaction, Handle: "lint", Text: "run the linter"}}
	m.picker.branches = []string{"main", "feature"}
}

// runSweepCmd runs cmd the way the program does — every member of a batch or a sequence on its own
// goroutine — and closes the channel once every member has returned. The Msgs are dropped: a tick is
// not followed, and what the sweep judges is the seam calls the Cmds themselves make. A member that
// never returns is the budget's to catch.
func runSweepCmd(cmd tea.Cmd) <-chan struct{} {
	done := make(chan struct{})
	var members sync.WaitGroup
	var run func(tea.Cmd)
	run = func(c tea.Cmd) {
		defer members.Done()
		if c == nil {
			return
		}
		msg := c()
		// tea.BatchMsg and the runtime's sequence Msg are both a slice of Cmds.
		if v := reflect.ValueOf(msg); v.IsValid() && v.Kind() == reflect.Slice && v.Type().Elem() == reflect.TypeOf(tea.Cmd(nil)) {
			for i := range v.Len() {
				members.Add(1)
				go run(v.Index(i).Interface().(tea.Cmd))
			}
		}
	}
	members.Add(1)
	go run(cmd)
	go func() {
		members.Wait()
		close(done)
	}()
	return done
}

// ----------------------------------------------------------------------------
// The fixture: a watch whose nine host seams record into one log
// ----------------------------------------------------------------------------

// sweepFixture is one watching Model over recording seams, and the log they share.
type sweepFixture struct {
	watching Model
	log      *seamLog
}

// newSweepFixture enters a watch over a Model whose nine host seams record every call into one log,
// with effort support seated so the dropdown offers /effort. running opens the watched Exchange. The
// log starts empty once the setup has read what it reads.
func newSweepFixture(t *testing.T, running bool) *sweepFixture {
	t.Helper()
	log := &seamLog{}
	opts := testOpts
	opts.Server = recServerHost{log, &fakeServerHost{
		list: func() []ServerChoice {
			return []ServerChoice{{Name: "test-host", Endpoint: "http://localhost:1234"}, {Name: "other", Endpoint: "http://other:1234"}}
		},
		switchTo: func(string) (ServerSwitchResult, error) { return ServerSwitchResult{}, nil },
		bind:     func(string) (ServerSwitchResult, error) { return ServerSwitchResult{}, nil },
	}}
	opts.Launcher = recLauncherHost{log, &fakeLauncherHost{}}
	opts.Config = recConfigHost{log, fakeConfigHost{}}
	opts.Settings = recSettingsHost{log, fakeSettingsHost{}}
	opts.GitActions = recGitActionsHost{log, &fakeGitActionsHost{branches: []string{"main", "feature"}}}
	opts.Schedules = recScheduler{log, &fakeScheduler{live: []schedule.Status{{ID: "sch-1", Name: "nightly", Cycle: time.Hour}}}}
	opts.Delegation = recDelegationHost{log, &fakeDelegationHost{targets: []ServerChoice{{Name: "other", Endpoint: "http://other:1234"}}}}
	opts.Sessions = recSessionHost{log, &fakeSessionHost{}}

	f := newWatchFixture(t, "watched", recordHeadEntries(), 3)
	m := newTestModelEng(t, recEngine{log, watchEngine()}, opts)
	m.hb.effort = domain.EffortSupport{
		Supported: true,
		Dialect:   domain.EffortDialectReasoning,
		Efforts:   []string{"low", "medium", "high"},
		Default:   "medium",
	}
	m, cmd := m.enterWatch(f.src)
	if !m.watch.isActive || cmd == nil {
		t.Fatal("setup: enterWatch did not enter watch mode")
	}
	m = step(t, m, cmd())
	if running {
		f.prompt("watched work", false)
		m = pollWatch(t, m)
		if m.state != stateRunning {
			t.Fatalf("setup: state = %v; want the watched run running", m.state)
		}
	}
	log.reset()
	return &sweepFixture{watching: m, log: log}
}

// seamLog is every host seam call the fixture's recorders saw, in order. The recorders run on the
// Update goroutine and on the Cmds' own, so mu guards calls.
type seamLog struct {
	mu    sync.Mutex
	calls []string
}

func (l *seamLog) add(call string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, call)
}

func (l *seamLog) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = nil
}

// acts is the log less the row-listing reads sweepRowReads names.
func (l *seamLog) acts() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var got []string
	for _, call := range l.calls {
		method, _, _ := strings.Cut(call, " ")
		if _, isRead := sweepRowReads[method]; !isRead {
			got = append(got, call)
		}
	}
	return got
}

// The recorders below wrap the existing fakes, one per seam. Each names its inner seam rather than
// embedding it, so a method added to the interface fails the build here instead of passing through
// unlogged.

type recEngine struct {
	log   *seamLog
	inner Engine
}

var _ Engine = recEngine{}

func (r recEngine) Submit(in domain.UserInput) error {
	r.log.add("Engine.Submit")
	return r.inner.Submit(in)
}

func (r recEngine) Step(ctx context.Context) (domain.StepResult, error) {
	r.log.add("Engine.Step")
	return r.inner.Step(ctx)
}

func (r recEngine) Snapshot() (domain.Session, error) {
	r.log.add("Engine.Snapshot")
	return r.inner.Snapshot()
}

func (r recEngine) CutSnapshot(dropExchanges int) (domain.Session, error) {
	r.log.add("Engine.CutSnapshot")
	return r.inner.CutSnapshot(dropExchanges)
}

func (r recEngine) Interject(ctx context.Context, in domain.UserInput) error {
	r.log.add("Engine.Interject")
	return r.inner.Interject(ctx, in)
}

func (r recEngine) InterjectChild(runID string, in domain.UserInput) error {
	r.log.add("Engine.InterjectChild")
	return r.inner.InterjectChild(runID, in)
}

func (r recEngine) InterjectChildNow(runID string, in domain.UserInput) error {
	r.log.add("Engine.InterjectChildNow")
	return r.inner.InterjectChildNow(runID, in)
}

func (r recEngine) StopChild(runID string) error {
	r.log.add("Engine.StopChild")
	return r.inner.StopChild(runID)
}

func (r recEngine) ClearContext() error {
	r.log.add("Engine.ClearContext")
	return r.inner.ClearContext()
}

func (r recEngine) AbortExchange() {
	r.log.add("Engine.AbortExchange")
	r.inner.AbortExchange()
}

func (r recEngine) SettleExchange() bool {
	r.log.add("Engine.SettleExchange")
	return r.inner.SettleExchange()
}

func (r recEngine) RestoreSession(s domain.Session) error {
	r.log.add("Engine.RestoreSession")
	return r.inner.RestoreSession(s)
}

func (r recEngine) InExchange() bool {
	r.log.add("Engine.InExchange")
	return r.inner.InExchange()
}

func (r recEngine) ContextFilesReport() domain.ContextFilesReport {
	r.log.add("Engine.ContextFilesReport")
	return r.inner.ContextFilesReport()
}

func (r recEngine) ContextEstimate() int {
	r.log.add("Engine.ContextEstimate")
	return r.inner.ContextEstimate()
}

func (r recEngine) Compact(ctx context.Context) (bool, error) {
	r.log.add("Engine.Compact")
	return r.inner.Compact(ctx)
}

func (r recEngine) SetMode(mode domain.Mode) {
	r.log.add("Engine.SetMode")
	r.inner.SetMode(mode)
}

func (r recEngine) SetConfineToWorkspace(on bool) {
	r.log.add("Engine.SetConfineToWorkspace")
	r.inner.SetConfineToWorkspace(on)
}

func (r recEngine) SetAllowRules(rules []domain.AllowRule) {
	r.log.add("Engine.SetAllowRules")
	r.inner.SetAllowRules(rules)
}

func (r recEngine) ConfineToWorkspace() bool {
	r.log.add("Engine.ConfineToWorkspace")
	return r.inner.ConfineToWorkspace()
}

func (r recEngine) UndoPreview() (undo.Step, bool) {
	r.log.add("Engine.UndoPreview")
	return r.inner.UndoPreview()
}

func (r recEngine) UndoRevert(generation uint64) (undo.Report, error) {
	r.log.add("Engine.UndoRevert")
	return r.inner.UndoRevert(generation)
}

func (r recEngine) RedoPreview() (undo.Step, bool) {
	r.log.add("Engine.RedoPreview")
	return r.inner.RedoPreview()
}

func (r recEngine) RedoRevert(generation uint64) (undo.Report, error) {
	r.log.add("Engine.RedoRevert")
	return r.inner.RedoRevert(generation)
}

func (r recEngine) UndoNote() string {
	r.log.add("Engine.UndoNote")
	return r.inner.UndoNote()
}

func (r recEngine) SetEffortOverride(effort domain.ThinkingEffort) {
	r.log.add("Engine.SetEffortOverride")
	r.inner.SetEffortOverride(effort)
}

func (r recEngine) ThinkingEffort() (domain.ThinkingEffort, domain.ThinkingEffort) {
	r.log.add("Engine.ThinkingEffort")
	return r.inner.ThinkingEffort()
}

func (r recEngine) Wake(ctx context.Context) (bool, error) {
	r.log.add("Engine.Wake")
	return r.inner.Wake(ctx)
}

func (r recEngine) TakeWorkflowNotes() (domain.UserInput, bool) {
	r.log.add("Engine.TakeWorkflowNotes")
	return r.inner.TakeWorkflowNotes()
}

func (r recEngine) StartRecipe(ctx context.Context, launch domain.RecipeLaunch) (string, error) {
	r.log.add("Engine.StartRecipe")
	return r.inner.StartRecipe(ctx, launch)
}

func (r recEngine) WorkflowPrompts() []domain.WorkflowPrompt {
	r.log.add("Engine.WorkflowPrompts")
	return r.inner.WorkflowPrompts()
}

func (r recEngine) AnswerWorkflowPrompt(id uint64, answer domain.WorkflowPromptAnswer) bool {
	r.log.add("Engine.AnswerWorkflowPrompt")
	return r.inner.AnswerWorkflowPrompt(id, answer)
}

func (r recEngine) Workflows() ([]workflow.Info, error) {
	r.log.add("Engine.Workflows")
	return r.inner.Workflows()
}

func (r recEngine) StopWorkflow(id string) error {
	r.log.add("Engine.StopWorkflow")
	return r.inner.StopWorkflow(id)
}

func (r recEngine) RerunFailed(id string) error {
	r.log.add("Engine.RerunFailed")
	return r.inner.RerunFailed(id)
}

func (r recEngine) KeepWorkflows() {
	r.log.add("Engine.KeepWorkflows")
	r.inner.KeepWorkflows()
}

func (r recEngine) MarkFork() {
	r.log.add("Engine.MarkFork")
	r.inner.MarkFork()
}

func (r recEngine) ResumeWorkflows() error {
	r.log.add("Engine.ResumeWorkflows")
	return r.inner.ResumeWorkflows()
}

type recSessionHost struct {
	log   *seamLog
	inner SessionHost
}

var _ SessionHost = recSessionHost{}

func (r recSessionHost) Save(
	sess domain.Session,
	transcript []byte,
	title string,
	userMsgs, ctxUsed int,
	usage, delegateUsage session.Usage,
	servedModels []string,
) error {
	r.log.add("SessionHost.Save")
	return r.inner.Save(sess, transcript, title, userMsgs, ctxUsed, usage, delegateUsage, servedModels)
}

func (r recSessionHost) Rotate() {
	r.log.add("SessionHost.Rotate")
	r.inner.Rotate()
}

func (r recSessionHost) List() ([]session.Meta, error) {
	r.log.add("SessionHost.List")
	return r.inner.List()
}

func (r recSessionHost) Load(id string) (session.Record, error) {
	r.log.add("SessionHost.Load")
	return r.inner.Load(id)
}

func (r recSessionHost) Activate(meta session.Meta) {
	r.log.add("SessionHost.Activate")
	r.inner.Activate(meta)
}

func (r recSessionHost) Delete(id string) error {
	r.log.add("SessionHost.Delete")
	return r.inner.Delete(id)
}

func (r recSessionHost) Rename(id, title string) error {
	r.log.add("SessionHost.Rename")
	return r.inner.Rename(id, title)
}

func (r recSessionHost) Fork(parent session.Meta, sess domain.Session, transcript []session.Entry, title string) (session.Meta, error) {
	r.log.add("SessionHost.Fork")
	return r.inner.Fork(parent, sess, transcript, title)
}

func (r recSessionHost) ActiveID() string {
	r.log.add("SessionHost.ActiveID")
	return r.inner.ActiveID()
}

func (r recSessionHost) LiveSessions() ([]LiveSession, error) {
	r.log.add("SessionHost.LiveSessions")
	return r.inner.LiveSessions()
}

func (r recSessionHost) WatchedSessions() ([]WatchedSession, []error) {
	r.log.add("SessionHost.WatchedSessions")
	return r.inner.WatchedSessions()
}

type recScheduler struct {
	log   *seamLog
	inner Scheduler
}

var _ Scheduler = recScheduler{}

func (r recScheduler) Add(spec schedule.Spec) (string, error) {
	r.log.add("Scheduler.Add")
	return r.inner.Add(spec)
}

func (r recScheduler) Stop(id string) error {
	r.log.add("Scheduler.Stop")
	return r.inner.Stop(id)
}

func (r recScheduler) List() []schedule.Status {
	r.log.add("Scheduler.List")
	return r.inner.List()
}

type recSettingsHost struct {
	log   *seamLog
	inner SettingsHost
}

var _ SettingsHost = recSettingsHost{}

func (r recSettingsHost) Rows() []SettingRow {
	r.log.add("SettingsHost.Rows")
	return r.inner.Rows()
}

func (r recSettingsHost) Write(path, value string) (string, error) {
	r.log.add("SettingsHost.Write " + path)
	return r.inner.Write(path, value)
}

func (r recSettingsHost) Reset(path string) error {
	r.log.add("SettingsHost.Reset " + path)
	return r.inner.Reset(path)
}

func (r recSettingsHost) SaveTo(target SettingTarget, path, value string) (SettingOutcome, error) {
	r.log.add("SettingsHost.SaveTo " + path)
	return r.inner.SaveTo(target, path, value)
}

func (r recSettingsHost) ResetIn(target SettingTarget, path string) (SettingOutcome, error) {
	r.log.add("SettingsHost.ResetIn " + path)
	return r.inner.ResetIn(target, path)
}

func (r recSettingsHost) Apply(path, value string, watched bool) (string, error) {
	r.log.add("SettingsHost.Apply " + path)
	return r.inner.Apply(path, value, watched)
}

type recConfigHost struct {
	log   *seamLog
	inner ConfigHost
}

var _ ConfigHost = recConfigHost{}

func (r recConfigHost) SaveHostAcknowledgement() (string, error) {
	r.log.add("ConfigHost.SaveHostAcknowledgement")
	return r.inner.SaveHostAcknowledgement()
}

func (r recConfigHost) ReloadConfig() (ConfigReload, error) {
	r.log.add("ConfigHost.ReloadConfig")
	return r.inner.ReloadConfig()
}

func (r recConfigHost) AwaitConfigChange(ctx context.Context) bool {
	r.log.add("ConfigHost.AwaitConfigChange")
	return r.inner.AwaitConfigChange(ctx)
}

func (r recConfigHost) MigrateKey(entry string) (string, error) {
	r.log.add("ConfigHost.MigrateKey")
	return r.inner.MigrateKey(entry)
}

func (r recConfigHost) KeepPlaintextKey(entry string) (string, error) {
	r.log.add("ConfigHost.KeepPlaintextKey")
	return r.inner.KeepPlaintextKey(entry)
}

func (r recConfigHost) MigrateSubAgentsServer(entry string) (string, error) {
	r.log.add("ConfigHost.MigrateSubAgentsServer")
	return r.inner.MigrateSubAgentsServer(entry)
}

func (r recConfigHost) RecordModelChoice(model string) (bool, error) {
	r.log.add("ConfigHost.RecordModelChoice")
	return r.inner.RecordModelChoice(model)
}

func (r recConfigHost) ExternalEditSpec(path string) (EditorCommand, error) {
	r.log.add("ConfigHost.ExternalEditSpec")
	return r.inner.ExternalEditSpec(path)
}

func (r recConfigHost) AddProjectRule(kind domain.AllowRuleKind, text string) error {
	r.log.add("ConfigHost.AddProjectRule")
	return r.inner.AddProjectRule(kind, text)
}

func (r recConfigHost) AdoptRules(proposals []domain.Proposal) error {
	r.log.add("ConfigHost.AdoptRules")
	return r.inner.AdoptRules(proposals)
}

func (r recConfigHost) RejectRules(proposals []domain.Proposal) error {
	r.log.add("ConfigHost.RejectRules")
	return r.inner.RejectRules(proposals)
}

func (r recConfigHost) RemoveRule(rule domain.AllowRule) error {
	r.log.add("ConfigHost.RemoveRule")
	return r.inner.RemoveRule(rule)
}

func (r recConfigHost) ProposedRules() ([]domain.Proposal, error) {
	r.log.add("ConfigHost.ProposedRules")
	return r.inner.ProposedRules()
}

type recServerHost struct {
	log   *seamLog
	inner ServerHost
}

var _ ServerHost = recServerHost{}

func (r recServerHost) Acts() ServerActs {
	r.log.add("ServerHost.Acts")
	return r.inner.Acts()
}

func (r recServerHost) Beat(ctx context.Context) heartbeat.Beat {
	r.log.add("ServerHost.Beat")
	return r.inner.Beat(ctx)
}

func (r recServerHost) Rebind(model string, contextWindow int, effortDialect domain.EffortDialect) (RebindResult, error) {
	r.log.add("ServerHost.Rebind")
	return r.inner.Rebind(model, contextWindow, effortDialect)
}

func (r recServerHost) List() []ServerChoice {
	r.log.add("ServerHost.List")
	return r.inner.List()
}

func (r recServerHost) Switch(name string) (ServerSwitchResult, error) {
	r.log.add("ServerHost.Switch")
	return r.inner.Switch(name)
}

func (r recServerHost) Bind(name string) (ServerSwitchResult, error) {
	r.log.add("ServerHost.Bind")
	return r.inner.Bind(name)
}

func (r recServerHost) RecordChoice(name string) (bool, error) {
	r.log.add("ServerHost.RecordChoice")
	return r.inner.RecordChoice(name)
}

func (r recServerHost) FollowFallback(name string) (ServerFallbackResult, error) {
	r.log.add("ServerHost.FollowFallback")
	return r.inner.FollowFallback(name)
}

type recLauncherHost struct {
	log   *seamLog
	inner LauncherHost
}

var _ LauncherHost = recLauncherHost{}

func (r recLauncherHost) Acts() LauncherActs {
	r.log.add("LauncherHost.Acts")
	return r.inner.Acts()
}

func (r recLauncherHost) Enabled() bool {
	r.log.add("LauncherHost.Enabled")
	return r.inner.Enabled()
}

func (r recLauncherHost) Profiles() ([]LaunchProfileChoice, error) {
	r.log.add("LauncherHost.Profiles")
	return r.inner.Profiles()
}

func (r recLauncherHost) Load(name string, progress func(step string)) (ProfileLoadResult, error) {
	r.log.add("LauncherHost.Load")
	return r.inner.Load(name, progress)
}

func (r recLauncherHost) Unload(endpoint string) (ActuationResult, error) {
	r.log.add("LauncherHost.Unload")
	return r.inner.Unload(endpoint)
}

func (r recLauncherHost) Stop(endpoint string) (ActuationResult, error) {
	r.log.add("LauncherHost.Stop")
	return r.inner.Stop(endpoint)
}

func (r recLauncherHost) RecordProfile(profile string) (bool, error) {
	r.log.add("LauncherHost.RecordProfile")
	return r.inner.RecordProfile(profile)
}

func (r recLauncherHost) Restore() (ProfileRestore, error) {
	r.log.add("LauncherHost.Restore")
	return r.inner.Restore()
}

type recDelegationHost struct {
	log   *seamLog
	inner DelegationHost
}

var _ DelegationHost = recDelegationHost{}

func (r recDelegationHost) Retarget(name string) error {
	r.log.add("DelegationHost.Retarget")
	return r.inner.Retarget(name)
}

func (r recDelegationHost) Targets() []ServerChoice {
	r.log.add("DelegationHost.Targets")
	return r.inner.Targets()
}

func (r recDelegationHost) RecordChoice(name string) (bool, error) {
	r.log.add("DelegationHost.RecordChoice")
	return r.inner.RecordChoice(name)
}

type recGitActionsHost struct {
	log   *seamLog
	inner GitActionsHost
}

var _ GitActionsHost = recGitActionsHost{}

func (r recGitActionsHost) Fetch(ctx context.Context, root string) (string, error) {
	r.log.add("GitActionsHost.Fetch")
	return r.inner.Fetch(ctx, root)
}

func (r recGitActionsHost) Pull(ctx context.Context, root string) (string, error) {
	r.log.add("GitActionsHost.Pull")
	return r.inner.Pull(ctx, root)
}

func (r recGitActionsHost) Push(ctx context.Context, root string) (string, error) {
	r.log.add("GitActionsHost.Push")
	return r.inner.Push(ctx, root)
}

func (r recGitActionsHost) Sync(ctx context.Context, root string) (string, error) {
	r.log.add("GitActionsHost.Sync")
	return r.inner.Sync(ctx, root)
}

func (r recGitActionsHost) Branches(ctx context.Context, root string) ([]string, error) {
	r.log.add("GitActionsHost.Branches")
	return r.inner.Branches(ctx, root)
}

func (r recGitActionsHost) Switch(ctx context.Context, root, name string) (string, error) {
	r.log.add("GitActionsHost.Switch")
	return r.inner.Switch(ctx, root, name)
}

func (r recGitActionsHost) Rebase(ctx context.Context, root string) (string, error) {
	r.log.add("GitActionsHost.Rebase")
	return r.inner.Rebase(ctx, root)
}
