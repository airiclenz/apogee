package tui

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"sync"

	tea "charm.land/bubbletea/v2"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/session"
	"github.com/airiclenz/apogee/internal/undo"
	"github.com/airiclenz/apogee/internal/workflow"
)

// ----------------------------------------------------------------------------
// Shared seam-test doubles (phase-2 detail plan §3 C1–C5)
// ----------------------------------------------------------------------------

// stubProgram stands in for *tea.Program in seam tests: it records every Msg the seam
// sends and, optionally, answers Approval requests (modelling the Update loop) so the
// rendezvous can be driven without a terminal. It is safe for concurrent use because the
// seam sends from many goroutines (the worker, concurrent Emit, the approver).
type stubProgram struct {
	mu         sync.Mutex
	msgs       []tea.Msg
	onApproval func(approvalReqMsg) // invoked inside Send for each approvalReqMsg, if set
	onAsk      func(askReqMsg)      // invoked inside Send for each askReqMsg, if set
	replies    sync.WaitGroup       // tracks async reply goroutines for a clean drain
}

// stubProgram satisfies the program seam.
var _ programSender = (*stubProgram)(nil)

func newStubProgram() *stubProgram { return &stubProgram{} }

// Send records msg and, for an Approval request, runs the configured answer hook. It never
// blocks, mirroring *tea.Program.Send.
func (s *stubProgram) Send(msg tea.Msg) {
	s.mu.Lock()
	s.msgs = append(s.msgs, msg)
	onApproval := s.onApproval
	onAsk := s.onAsk
	s.mu.Unlock()
	if req, ok := msg.(approvalReqMsg); ok && onApproval != nil {
		onApproval(req)
	}
	if req, ok := msg.(askReqMsg); ok && onAsk != nil {
		onAsk(req)
	}
}

// replyWith makes the stub answer every Approval asynchronously, from its own goroutine —
// modelling the Update loop replying after the human's keypress. Call wait to drain those
// goroutines before the test ends.
func (s *stubProgram) replyWith(decision domain.ApprovalDecision) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onApproval = func(req approvalReqMsg) {
		s.replies.Add(1)
		go func() {
			defer s.replies.Done()
			req.Reply <- decision
		}()
	}
}

// answerWith makes the stub answer every ask_user question asynchronously, from its own
// goroutine — modelling the Update loop replying after the human types an answer (P3.11).
// Call wait to drain those goroutines before the test ends.
func (s *stubProgram) answerWith(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onAsk = func(req askReqMsg) {
		s.replies.Add(1)
		go func() {
			defer s.replies.Done()
			req.Reply <- domain.AskAnswer{Text: text}
		}()
	}
}

// wait drains the async reply goroutines started by replyWith / answerWith.
func (s *stubProgram) wait() { s.replies.Wait() }

// messages returns a copy of the captured Msgs in send order.
func (s *stubProgram) messages() []tea.Msg {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]tea.Msg, len(s.msgs))
	copy(out, s.msgs)
	return out
}

// events returns the domain.Events carried by the captured eventMsgs, in order.
func (s *stubProgram) events() []domain.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []domain.Event
	for _, m := range s.msgs {
		if e, ok := m.(eventMsg); ok {
			out = append(out, e.Event)
		}
	}
	return out
}

// ----------------------------------------------------------------------------
// A scriptable engine
// ----------------------------------------------------------------------------

// fakeEngine is a scriptable Engine for seam tests. Submit and Step are closures so each
// test scripts the drive sequence — queued results, errors, event emission, or a
// ctx-honouring block. It records Submit/Step calls for assertions.
type fakeEngine struct {
	mu         sync.Mutex
	submitted  []domain.UserInput
	stepCalls  int
	modeSet    []domain.Mode // records SetMode calls (Shift+Tab drove the engine)
	mode       domain.Mode   // the live rung SetMode moved this engine to ("" ⇒ never moved)
	confineSet []bool        // records SetConfineToWorkspace calls (the /confine command)
	confine    bool          // the live blast radius ConfineToWorkspace reports; SetConfineToWorkspace swaps it

	allowRules [][]domain.AllowRule // records SetAllowRules calls, in order

	effortSet         []domain.ThinkingEffort // records SetEffortOverride calls (the /effort command)
	effortOverride    domain.ThinkingEffort   // the live session override ThinkingEffort reports as its first layer
	effortProfile     domain.ThinkingEffort   // the bound profile's own effort — scripted, never moved from the TUI
	isReasoningPaused bool                    // the engine holds reasoning off after a stall — scripted
	isPausedUntilEnd  bool                    // that pause outlasts file changes — scripted

	clearCalls   int  // records ClearContext calls (the /clear command)
	abortCalls   int  // records AbortExchange calls (the /clear close of an interrupted Exchange)
	settleCalls  int  // records SettleExchange calls (the cancel fold's close, keeping finished Turns)
	settleDrops  bool // the value SettleExchange reports: true models the lone-opening fallback to abort
	compactCalls int  // records Compact calls (the /compact command)

	restoreCalls []domain.Session // records RestoreSession calls (the in-TUI resume primitive), in order
	cutCalls     []int            // records CutSnapshot's drop counts (the /fork cut), in order
	inExchange   bool             // the value InExchange reports; a test sets it to model a mid-Exchange restore

	contextReport  domain.ContextFilesReport // the value ContextFilesReport returns (the zero value: no context files)
	contextReports int                       // how many times ContextFilesReport was read (once per session boundary)
	ctxEstimate    int                       // the value ContextEstimate returns (0: no estimate, so the gauge stays dark until usage)

	interjected []domain.UserInput // records Interject calls (the worker's between-Steps delivery), in order

	childInterjected []childInterjection // records InterjectChild calls (a message addressed to a running child), in order

	undoStep    undo.Step   // the step UndoPreview answers with; the zero value plus undoStepOK false is "nothing to undo"
	undoStepOK  bool        // whether UndoPreview reports a step at all
	undoReport  undo.Report // the report a permitted UndoRevert returns
	undoErr     error       // the refusal UndoRevert returns instead (a stale generation, an empty journal)
	undoReverts []uint64    // records the generations UndoRevert was called with, in order
	undoNote    string      // the reason UndoNote reports ("" ⇒ snapshots in force, the widest coverage)

	redoStep    undo.Step   // the step RedoPreview answers with; the zero value plus redoStepOK false is "nothing to redo"
	redoStepOK  bool        // whether RedoPreview reports a step at all
	redoReport  undo.Report // the report a permitted RedoRevert returns
	redoErr     error       // the refusal RedoRevert returns instead (a stale generation, an empty stack)
	redoReverts []uint64    // records the generations RedoRevert was called with, in order

	submitFn         func(domain.UserInput) error
	stepFn           func(ctx context.Context, call int) (domain.StepResult, error)
	snapshotFn       func() (domain.Session, error)
	clearFn          func() error
	restoreFn        func(domain.Session) error // scripted RestoreSession error (nil ⇒ success)
	compactFn        func(context.Context) (skipped bool, err error)
	interjectFn      func(domain.UserInput) error         // scripted Interject error (nil ⇒ committed)
	interjectChildFn func(string, domain.UserInput) error // scripted InterjectChild error (nil ⇒ queued)

	childStops  []string           // records StopChild calls (^x on a delegation), by run id, in order
	stopChildFn func(string) error // scripted StopChild error (nil ⇒ stopped)

	wakeCalls     int                                 // records Wake calls (the idle wake on a background workflow's end)
	wakeFn        func(context.Context) (bool, error) // scripted Wake answer (nil ⇒ nothing held, no wake)
	workflowNotes []domain.UserInput                  // what TakeWorkflowNotes hands over, one per call, oldest first
	notesTaken    int                                 // records TakeWorkflowNotes calls that handed a note over

	recipeLaunches []domain.RecipeLaunch                                      // records StartRecipe calls, in order
	startRecipeFn  func(context.Context, domain.RecipeLaunch) (string, error) // scripted StartRecipe answer (nil ⇒ no id, no error)

	workflowPrompts []domain.WorkflowPrompt // what WorkflowPrompts lists, oldest first; an answer takes its prompt off
	promptListings  int                     // records WorkflowPrompts calls
	promptAnswers   []workflowPromptAnswer  // records AnswerWorkflowPrompt calls that found their prompt, in order

	workflowInfos    []workflow.Info // what Workflows lists, oldest first
	workflowsErr     error           // what Workflows fails with (nil ⇒ it lists workflowInfos)
	workflowListings int             // records Workflows calls

	workflowStops  []string           // records StopWorkflow calls (^x in the /workflows detail), in order
	stopWorkflowFn func(string) error // scripted StopWorkflow error (nil ⇒ stopped)
	workflowReruns []string           // records RerunFailed calls (^r in the /workflows detail), in order
	rerunFn        func(string) error // scripted RerunFailed error (nil ⇒ started)

	keepMarked  bool   // a KeepWorkflows call no boundary has consumed yet
	clearKept   []bool // per ClearContext call, in order: whether KeepWorkflows marked it
	restoreKept []bool // per RestoreSession call, in order: whether KeepWorkflows marked it
	forkMarked  bool   // a MarkFork call no boundary has consumed yet
	restoreFork []bool // per RestoreSession call, in order: whether MarkFork marked it
	resumeCalls int    // records ResumeWorkflows calls
	resumeErr   error  // what ResumeWorkflows fails with (nil ⇒ resumed)
}

// workflowPromptAnswer is one recorded AnswerWorkflowPrompt call: the prompt's id and the answer.
type workflowPromptAnswer struct {
	id     uint64
	answer domain.WorkflowPromptAnswer
}

// childInterjection is one recorded InterjectChild or InterjectChildNow call: the run it addressed,
// the message, and whether it was sent now.
type childInterjection struct {
	runID string
	input domain.UserInput
	now   bool
}

// fakeEngine satisfies the narrow Engine seam the worker drives.
var _ Engine = (*fakeEngine)(nil)

func (f *fakeEngine) Submit(in domain.UserInput) error {
	f.mu.Lock()
	f.submitted = append(f.submitted, in)
	fn := f.submitFn
	f.mu.Unlock()
	if fn != nil {
		return fn(in)
	}
	return nil
}

func (f *fakeEngine) Step(ctx context.Context) (domain.StepResult, error) {
	f.mu.Lock()
	call := f.stepCalls
	f.stepCalls++
	fn := f.stepFn
	f.mu.Unlock()
	return fn(ctx, call)
}

// Interject records the delivery the worker attempted at a between-Steps boundary and answers
// with whatever the test scripted (nil ⇒ committed). A scripted refusal models the real Agent's
// ErrNoOpenExchange / empty-input guards without needing an engine in a particular state. It
// mirrors Submit: the call is recorded whether or not it is refused, so a test can prove that a
// refusal STOPPED the drain rather than merely skipping a row. The ctx is not recorded: the fake
// resolves nothing, so the only thing the worker passes through it is the Step's own context.
func (f *fakeEngine) Interject(_ context.Context, in domain.UserInput) error {
	f.mu.Lock()
	f.interjected = append(f.interjected, in)
	fn := f.interjectFn
	f.mu.Unlock()
	if fn != nil {
		return fn(in)
	}
	return nil
}

// Wake records the call and answers with whatever the test scripted — nil models an engine with
// no finish note held, which opens nothing.
func (f *fakeEngine) Wake(ctx context.Context) (bool, error) {
	f.mu.Lock()
	f.wakeCalls++
	fn := f.wakeFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return false, nil
}

// wakes reports how many times Wake was called.
func (f *fakeEngine) wakes() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.wakeCalls
}

// TakeWorkflowNotes hands over the oldest scripted note and takes it, or reports false when none is
// left — the fake holds no Exchange state, so the open-Exchange half of the contract is the
// worker's to honour (it drains only once the Exchange is open).
func (f *fakeEngine) TakeWorkflowNotes() (domain.UserInput, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.workflowNotes) == 0 {
		return domain.UserInput{}, false
	}
	note := f.workflowNotes[0]
	f.workflowNotes = f.workflowNotes[1:]
	f.notesTaken++
	return note, true
}

// StartRecipe records the launch and answers with whatever the test scripted — nil models a launch
// that started with an empty id, which no test relies on.
func (f *fakeEngine) StartRecipe(ctx context.Context, launch domain.RecipeLaunch) (string, error) {
	f.mu.Lock()
	f.recipeLaunches = append(f.recipeLaunches, launch)
	fn := f.startRecipeFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, launch)
	}
	return "", nil
}

// WorkflowPrompts lists the scripted waiting prompts and counts the call.
func (f *fakeEngine) WorkflowPrompts() []domain.WorkflowPrompt {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.promptListings++
	return slices.Clone(f.workflowPrompts)
}

// AnswerWorkflowPrompt takes the prompt id off the scripted list and records the answer, reporting
// false — and recording nothing — when no such prompt waits.
func (f *fakeEngine) AnswerWorkflowPrompt(id uint64, answer domain.WorkflowPromptAnswer) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	index := slices.IndexFunc(f.workflowPrompts, func(prompt domain.WorkflowPrompt) bool { return prompt.ID == id })
	if index < 0 {
		return false
	}
	f.workflowPrompts = slices.Delete(f.workflowPrompts, index, index+1)
	f.promptAnswers = append(f.promptAnswers, workflowPromptAnswer{id: id, answer: answer})
	return true
}

// Workflows lists the scripted workflows, or fails with the scripted error, and counts the call.
func (f *fakeEngine) Workflows() ([]workflow.Info, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.workflowListings++
	if f.workflowsErr != nil {
		return nil, f.workflowsErr
	}
	return slices.Clone(f.workflowInfos), nil
}

// answers reports the AnswerWorkflowPrompt calls that found their prompt, in order.
func (f *fakeEngine) answers() []workflowPromptAnswer {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.promptAnswers)
}

// listings reports how many times WorkflowPrompts was called.
func (f *fakeEngine) listings() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.promptListings
}

// launches reports the StartRecipe calls, in order.
func (f *fakeEngine) launches() []domain.RecipeLaunch {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.recipeLaunches)
}

// interjections reports the inputs Interject was handed, in delivery order — empty when the
// worker delivered nothing.
func (f *fakeEngine) interjections() []domain.UserInput {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]domain.UserInput(nil), f.interjected...)
}

// InterjectChild records the message the UI addressed to a running child and answers with whatever
// the test scripted (nil ⇒ queued). A scripted refusal models the real Agent's domain.ErrNoSuchChild
// without needing a live child tree. Like Interject it records the call whether or not it is
// refused — and unlike Interject it is called from the Update goroutine, so it takes the same mutex
// every other fake seam does.
func (f *fakeEngine) InterjectChild(runID string, in domain.UserInput) error {
	return f.recordChildInterjection(runID, in, false)
}

// InterjectChildNow is InterjectChild's recording for a message sent now: the same log, marked now,
// and the same scripted answer.
func (f *fakeEngine) InterjectChildNow(runID string, in domain.UserInput) error {
	return f.recordChildInterjection(runID, in, true)
}

// recordChildInterjection logs one addressed message and answers with the scripted refusal, if any.
func (f *fakeEngine) recordChildInterjection(runID string, in domain.UserInput, now bool) error {
	f.mu.Lock()
	f.childInterjected = append(f.childInterjected, childInterjection{runID: runID, input: in, now: now})
	fn := f.interjectChildFn
	f.mu.Unlock()
	if fn != nil {
		return fn(runID, in)
	}
	return nil
}

// StopWorkflow records the workflow the view asked to stop and answers with whatever the test
// scripted (nil ⇒ stopped). It is called from a tea.Cmd, so it takes the mutex.
func (f *fakeEngine) StopWorkflow(id string) error {
	f.mu.Lock()
	f.workflowStops = append(f.workflowStops, id)
	fn := f.stopWorkflowFn
	f.mu.Unlock()
	if fn != nil {
		return fn(id)
	}
	return nil
}

// RerunFailed records the workflow the view asked to re-run and answers with whatever the test
// scripted (nil ⇒ started). It is called from a tea.Cmd, so it takes the mutex.
func (f *fakeEngine) RerunFailed(id string) error {
	f.mu.Lock()
	f.workflowReruns = append(f.workflowReruns, id)
	fn := f.rerunFn
	f.mu.Unlock()
	if fn != nil {
		return fn(id)
	}
	return nil
}

// KeepWorkflows marks the next ClearContext or RestoreSession as kept, as the engine does; the
// boundary that consumes the mark records it (clearKept, restoreKept).
func (f *fakeEngine) KeepWorkflows() {
	f.mu.Lock()
	f.keepMarked = true
	f.mu.Unlock()
}

// MarkFork marks the next ClearContext or RestoreSession as a fork's, as the engine does; the
// boundary that consumes the mark records it on a restore (restoreFork) and drops it on a clear.
func (f *fakeEngine) MarkFork() {
	f.mu.Lock()
	f.forkMarked = true
	f.mu.Unlock()
}

// ResumeWorkflows records the call and answers with the scripted error (nil ⇒ resumed).
func (f *fakeEngine) ResumeWorkflows() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resumeCalls++
	return f.resumeErr
}

// restoreForks returns a copy of restoreFork: per RestoreSession call, whether MarkFork marked it.
func (f *fakeEngine) restoreForks() []bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.restoreFork)
}

// boundaryKeeps returns copies of clearKept and restoreKept and the ResumeWorkflows call count.
func (f *fakeEngine) boundaryKeeps() (clears, restores []bool, resumes int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.clearKept), slices.Clone(f.restoreKept), f.resumeCalls
}

// workflowActions returns copies of the ids StopWorkflow and RerunFailed were called with, in order.
func (f *fakeEngine) workflowActions() (stops, reruns []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.workflowStops), slices.Clone(f.workflowReruns)
}

// StopChild records the run the UI asked to stop and answers with whatever the test scripted
// (nil ⇒ stopped). Called from the Update goroutine like InterjectChild, so it takes the same mutex.
func (f *fakeEngine) StopChild(runID string) error {
	f.mu.Lock()
	f.childStops = append(f.childStops, runID)
	fn := f.stopChildFn
	f.mu.Unlock()
	if fn != nil {
		return fn(runID)
	}
	return nil
}

// stoppedChildren returns a copy of the run ids StopChild was called with, in order.
func (f *fakeEngine) stoppedChildren() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.childStops...)
}

// childInterjections reports the calls InterjectChild was handed, in order — empty when the UI
// addressed no child.
func (f *fakeEngine) childInterjections() []childInterjection {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]childInterjection(nil), f.childInterjected...)
}

func (f *fakeEngine) Snapshot() (domain.Session, error) {
	if f.snapshotFn != nil {
		return f.snapshotFn()
	}
	return domain.Session{}, nil
}

// CutSnapshot answers the Snapshot script: the fake keeps no message history to cut, so the count
// is recorded (cutCalls) rather than interpreted.
func (f *fakeEngine) CutSnapshot(dropExchanges int) (domain.Session, error) {
	f.mu.Lock()
	f.cutCalls = append(f.cutCalls, dropExchanges)
	f.mu.Unlock()
	return f.Snapshot()
}
func (f *fakeEngine) ClearContext() error {
	f.mu.Lock()
	f.clearCalls++
	f.clearKept = append(f.clearKept, f.keepMarked)
	f.keepMarked = false
	f.forkMarked = false
	fn := f.clearFn
	f.mu.Unlock()
	if fn != nil {
		return fn()
	}
	return nil
}

func (f *fakeEngine) AbortExchange() {
	f.mu.Lock()
	f.abortCalls++
	f.inExchange = false // the real Agent returns to a clean boundary; InExchange reads false after
	f.mu.Unlock()
}

// SettleExchange records the call and answers with the scripted settleDrops; the fake holds no
// conversation, so whether finished Turns exist is the test's to say. Like the real Agent it
// leaves the engine at a clean boundary either way.
func (f *fakeEngine) SettleExchange() (dropped bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.settleCalls++
	f.inExchange = false
	return f.settleDrops
}

func (f *fakeEngine) RestoreSession(snap domain.Session) error {
	f.mu.Lock()
	f.restoreCalls = append(f.restoreCalls, snap)
	f.restoreKept = append(f.restoreKept, f.keepMarked)
	f.keepMarked = false
	f.restoreFork = append(f.restoreFork, f.forkMarked)
	f.forkMarked = false
	fn := f.restoreFn
	f.mu.Unlock()
	if fn != nil {
		return fn(snap)
	}
	return nil
}

func (f *fakeEngine) InExchange() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.inExchange
}

// ContextFilesReport answers with whatever the test scripted (the zero value — no files — for
// every test that does not care) and counts the reads, so a test can prove the UI takes the
// report once per session boundary rather than on every repaint.
func (f *fakeEngine) ContextFilesReport() domain.ContextFilesReport {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.contextReports++
	return f.contextReport
}

// ContextEstimate answers with whatever the test scripted — 0 for every test that does not care,
// so a fixture's right slot keeps its hints until a UsageEvent lights the gauge.
func (f *fakeEngine) ContextEstimate() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ctxEstimate
}

// contextReads reports how many times the UI read the context-files report.
func (f *fakeEngine) contextReads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.contextReports
}

// restores reports the snapshots RestoreSession was handed, in order — empty when the UI never
// drove a resume.
func (f *fakeEngine) restores() []domain.Session {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]domain.Session(nil), f.restoreCalls...)
}

func (f *fakeEngine) Compact(ctx context.Context) (bool, error) {
	f.mu.Lock()
	f.compactCalls++
	fn := f.compactFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return false, nil
}

func (f *fakeEngine) SetMode(m domain.Mode) {
	f.mu.Lock()
	f.modeSet = append(f.modeSet, m)
	f.mode = m
	f.mu.Unlock()
}

// liveMode reports the rung this engine was last moved to — "" while nothing has moved it, which is
// the state a freshly built fake is in. It is the counterpart of the confine field above: the real
// holder answers Mode() the same way (cmd/apogee/wire_engine.go), and it is what the settings host's
// live overlay reads.
func (f *fakeEngine) liveMode() domain.Mode {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.mode
}

// modesSet reports the modes SetMode was called with, in order.
func (f *fakeEngine) modesSet() []domain.Mode {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]domain.Mode(nil), f.modeSet...)
}

func (f *fakeEngine) SetConfineToWorkspace(confine bool) {
	f.mu.Lock()
	f.confineSet = append(f.confineSet, confine)
	f.confine = confine
	f.mu.Unlock()
}

func (f *fakeEngine) SetAllowRules(rules []domain.AllowRule) {
	f.mu.Lock()
	f.allowRules = append(f.allowRules, rules)
	f.mu.Unlock()
}

func (f *fakeEngine) ConfineToWorkspace() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.confine
}

// UndoPreview answers with the step the test scripted, so a /undo preview note can be asserted
// without a journal behind it.
func (f *fakeEngine) UndoPreview() (undo.Step, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.undoStep, f.undoStepOK
}

// UndoRevert records the generation the confirm quoted — the stale-preview guard's whole input —
// and answers with the scripted report or refusal.
func (f *fakeEngine) UndoRevert(generation uint64) (undo.Report, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.undoReverts = append(f.undoReverts, generation)
	return f.undoReport, f.undoErr
}

// UndoNote answers with the scripted reason, so the note an empty journal earns can be asserted
// both ways: snapshot-backed (empty) and funnel-only (a reason to name).
func (f *fakeEngine) UndoNote() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.undoNote
}

// RedoPreview answers with the step the test scripted, UndoPreview's mirror over the redo stack.
func (f *fakeEngine) RedoPreview() (undo.Step, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.redoStep, f.redoStepOK
}

// RedoRevert records the generation the confirm quoted and answers with the scripted report or
// refusal, exactly as UndoRevert does for the other stack.
func (f *fakeEngine) RedoRevert(generation uint64) (undo.Report, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.redoReverts = append(f.redoReverts, generation)
	return f.redoReport, f.redoErr
}

// SetEffortOverride records the level the /effort command drove and swaps the live override, so a
// test can prove both that the door was called and that the note afterwards reads back the result.
func (f *fakeEngine) SetEffortOverride(e domain.ThinkingEffort) {
	f.mu.Lock()
	f.effortSet = append(f.effortSet, e)
	f.effortOverride = e
	f.mu.Unlock()
}

// ThinkingEffort answers with the two layers the test scripted: the live override (moved by
// SetEffortOverride above) and the bound profile's own setting, which no TUI call can change.
func (f *fakeEngine) ThinkingEffort() (override, profile domain.ThinkingEffort) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.effortOverride, f.effortProfile
}

// ReasoningPaused answers what the test scripted: the engine holding reasoning off after a stall.
func (f *fakeEngine) ReasoningPaused() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.isReasoningPaused
}

// ReasoningPausedUntilExchangeEnd answers what the test scripted: a pause no file change ends.
func (f *fakeEngine) ReasoningPausedUntilExchangeEnd() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.isReasoningPaused && f.isPausedUntilEnd
}

// effortsSet reports the levels SetEffortOverride was called with, in order — empty when the UI
// never drove it (what /effort leaves behind until a row of its picker is accepted).
func (f *fakeEngine) effortsSet() []domain.ThinkingEffort {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]domain.ThinkingEffort(nil), f.effortSet...)
}

// confinesSet reports the blast-radius values SetConfineToWorkspace was called with, in order —
// empty when the UI never drove it (what a parse-only /confine line must leave behind).
func (f *fakeEngine) confinesSet() []bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]bool(nil), f.confineSet...)
}

// submits reports how many times Submit was called.
func (f *fakeEngine) submits() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.submitted)
}

// aborts reports how many times AbortExchange was called (/clear threw an interrupted Exchange away).
func (f *fakeEngine) aborts() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.abortCalls
}

// settles reports how many times SettleExchange was called (a cancel closed the Exchange keeping
// its finished Turns).
func (f *fakeEngine) settles() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.settleCalls
}

// steps reports how many times Step was called.
func (f *fakeEngine) steps() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stepCalls
}

// ----------------------------------------------------------------------------
// A recording SessionHost
// ----------------------------------------------------------------------------

// savedCall records one SessionHost.Save the Model made, so a test can assert the payload it
// persisted per Turn (the snapshot, the encoded transcript blob, and the derived metadata). id is
// the active session id the fake host minted/reused for this Save, so a test can prove that a
// Rotate opened a fresh session.
type savedCall struct {
	id            string
	sess          domain.Session
	transcript    []byte
	title         string
	userMsgs      int
	ctxUsed       int
	usage         session.Usage
	delegateUsage session.Usage
	servedModels  []string
}

// fakeSessionHost is a recording SessionHost for the save-pipeline tests: it captures every Save,
// counts Rotates, and can be scripted to fail Saves (saveErr) so the ok↔fail note transitions are
// provable without a store. It models the real host's id lifecycle — Save mints an id when the
// session is inactive and reuses it thereafter, Rotate closes the session so the next Save mints a
// fresh id — so the /clear|/new rotate contract is provable without the store. It is
// concurrency-safe because a save Cmd runs on its own goroutine.
type fakeSessionHost struct {
	mu       sync.Mutex
	saves    []savedCall
	renames  []renameCall // every Rename asked for, in order (the browser's `r` and generated titles)
	forks    []forkCall   // every Fork asked for, in order (/fork through the record write queue)
	rotates  int
	activeID string
	minted   int   // ids handed out so far, so a rotated session gets a distinct one
	saveErr  error // when non-nil, every Save fails with it (the ok→fail transition)
	// renameErr scripts a Rename failure — the store's ENOENT when the record is not on disk yet,
	// which is what a title answering inside the first Save's window actually hits.
	renameErr error
	// forkErr scripts a Fork failure (the store refusing the child's write).
	forkErr error

	// The browser-side store (item 7): the /sessions overlay lists/loads/deletes/renames these
	// records. seed populates it; Load makes a record active, so a test can prove that resuming
	// switches which file later Saves target. listErr/loadErr script the corresponding failures.
	stored  map[string]session.Record
	listErr error
	loadErr error
	// deleteErr scripts a Delete refusal — the host's HeldError for a record another apogee has
	// open — leaving the record in place, as the real host does.
	deleteErr error
	// live is what LiveSessions answers — the sessions another instance is running — and liveErr a
	// scripted failure to list them.
	live    []LiveSession
	liveErr error
	// watched and unreadable are what WatchedSessions answers — the watched homes' sessions and
	// the homes that would not read — and watchedReads counts how often it was asked.
	watched      []WatchedSession
	unreadable   []error
	watchedReads int
}

// seed adds a record to the fake store so the /sessions browser can list/load it.
func (h *fakeSessionHost) seed(rec session.Record) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stored == nil {
		h.stored = map[string]session.Record{}
	}
	h.stored[rec.Meta.ID] = rec
}

// fakeSessionHost satisfies the persistence seam the Model drives.
var _ SessionHost = (*fakeSessionHost)(nil)

func (h *fakeSessionHost) Save(
	sess domain.Session,
	transcript []byte,
	title string,
	userMsgs, ctxUsed int,
	usage, delegateUsage session.Usage,
	servedModels []string,
) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.activeID == "" {
		h.minted++
		h.activeID = fmt.Sprintf("s%d", h.minted)
	}
	h.saves = append(h.saves, savedCall{
		id: h.activeID, sess: sess, transcript: transcript, title: title,
		userMsgs: userMsgs, ctxUsed: ctxUsed, usage: usage, delegateUsage: delegateUsage,
		servedModels: servedModels,
	})
	return h.saveErr
}

func (h *fakeSessionHost) Rotate() {
	h.mu.Lock()
	h.rotates++
	h.activeID = "" // close the session; the next Save mints a fresh id
	h.mu.Unlock()
}

func (h *fakeSessionHost) List() ([]session.Meta, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.listErr != nil {
		return nil, h.listErr
	}
	metas := make([]session.Meta, 0, len(h.stored))
	for _, rec := range h.stored {
		metas = append(metas, rec.Meta)
	}
	sort.Slice(metas, func(i, j int) bool { return metas[i].UpdatedAt.After(metas[j].UpdatedAt) })
	return metas, nil
}

func (h *fakeSessionHost) LiveSessions() ([]LiveSession, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.liveErr != nil {
		return nil, h.liveErr
	}
	return slices.Clone(h.live), nil
}

func (h *fakeSessionHost) WatchedSessions() ([]WatchedSession, []error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.watchedReads++
	return slices.Clone(h.watched), slices.Clone(h.unreadable)
}

func (h *fakeSessionHost) Load(id string) (session.Record, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.loadErr != nil {
		return session.Record{}, h.loadErr
	}
	rec, ok := h.stored[id]
	if !ok {
		return session.Record{}, fmt.Errorf("no session %q", id)
	}
	return rec, nil // Load does not activate; Activate does, only after a confirmed restore
}

func (h *fakeSessionHost) Activate(meta session.Meta) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.activeID = meta.ID // later Saves update the activated session's file
}

func (h *fakeSessionHost) Delete(id string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.deleteErr != nil {
		return h.deleteErr
	}
	delete(h.stored, id)
	return nil
}

// failRenames scripts every subsequent Rename to fail with err (nil restores success). It takes the
// lock because a write Cmd may be running when a test flips it.
func (h *fakeSessionHost) failRenames(err error) {
	h.mu.Lock()
	h.renameErr = err
	h.mu.Unlock()
}

func (h *fakeSessionHost) Rename(id, title string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.renames = append(h.renames, renameCall{id: id, title: title}) // recorded even when it fails
	if h.renameErr != nil {
		return h.renameErr
	}
	if rec, ok := h.stored[id]; ok {
		rec.Meta.Title = title
		h.stored[id] = rec
	}
	return nil
}

// forkCall is one child record the host was asked to cut: the inputs as Fork received them, and
// the parent id the fake stamped — its own active id, as the real host stamps its own identity
// rather than trusting the parent Meta it was handed.
type forkCall struct {
	parent     session.Meta
	sess       domain.Session
	transcript []session.Entry
	title      string
	parentID   string
}

// Fork models the real host's fork: it mints a child id, stamps ParentID from the fake's OWN
// active id (falling back to parent.ID when none is active), counts UserMsgs by Save's rule, and
// stores the child so the browser can list and load it — activating nothing. Every call is
// recorded whether or not it fails.
func (h *fakeSessionHost) Fork(
	parent session.Meta,
	sess domain.Session,
	transcript []session.Entry,
	title string,
) (session.Meta, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	parentID := h.activeID
	if parentID == "" {
		parentID = parent.ID
	}
	h.forks = append(h.forks, forkCall{
		parent: parent, sess: sess, transcript: transcript, title: title, parentID: parentID,
	})
	if h.forkErr != nil {
		return session.Meta{}, h.forkErr
	}
	h.minted++
	meta := session.Meta{
		ID:       fmt.Sprintf("s%d", h.minted),
		Title:    title,
		ParentID: parentID,
		UserMsgs: session.UserMessageCount(transcript),
	}
	blob, err := session.EncodeTranscript(transcript)
	if err != nil {
		return session.Meta{}, err
	}
	if h.stored == nil {
		h.stored = map[string]session.Record{}
	}
	h.stored[meta.ID] = session.Record{
		RecordVersion: session.RecordVersion, Meta: meta, Transcript: blob, Session: sess,
	}
	return meta, nil
}

// forkCalls returns a copy of the recorded Forks in order.
func (h *fakeSessionHost) forkCalls() []forkCall {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]forkCall(nil), h.forks...)
}

// renameCall is one title the host was asked to store. It is recorded whether or not a matching
// record was seeded, so a naming test can prove WHAT was renamed to what without a store.
type renameCall struct {
	id    string
	title string
}

// renamedTitles returns a copy of the recorded Renames in order.
func (h *fakeSessionHost) renamedTitles() []renameCall {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]renameCall(nil), h.renames...)
}

func (h *fakeSessionHost) ActiveID() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.activeID
}

// savedCalls returns a copy of the recorded Saves in order.
func (h *fakeSessionHost) savedCalls() []savedCall {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]savedCall(nil), h.saves...)
}

// rotateCount returns how many times the Model closed the active session (via /clear|/new or a
// load switching the id).
func (h *fakeSessionHost) rotateCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.rotates
}

// stepResult is one scripted Step outcome.
type stepResult struct {
	res domain.StepResult
	err error
}

// scriptedSteps returns a stepFn that yields results in order; once exhausted it reports a
// terminal StatusExchangeComplete, so a buggy drive loop terminates rather than spinning.
func scriptedSteps(results ...stepResult) func(context.Context, int) (domain.StepResult, error) {
	return func(_ context.Context, call int) (domain.StepResult, error) {
		if call >= len(results) {
			return domain.StepResult{Status: domain.StatusExchangeComplete}, nil
		}
		return results[call].res, results[call].err
	}
}
