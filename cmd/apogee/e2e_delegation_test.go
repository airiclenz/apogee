package main

// T-03 and T-04 of the v0.17.1 release checklist — "a running delegation reaches the session
// record" and "the delegate-max-steps cap and honest partial results" — as tests.
//
// Both were manual for the same reason: a delegation only misbehaves against a live model that
// keeps asking for tools, and nobody could kill a TUI mid-delegation and reopen it. The scripted
// upstream supplies both halves. testdata/stubllm/delegate-hang.yaml gives a child that does one
// real piece of work and then never answers again, which is what makes "still running" a fact a
// test can hold still; testdata/stubllm/delegate-cap.yaml gives a child that would keep calling
// tools for four turns, so that a cap of three is a cap the run really meets.
//
// Everything about a delegation lives inside its block, and a delegation block is COLLAPSED by
// default (layout.md): the child's cards, its error line and the result handed back to the parent
// are all elided until the block is opened. That is why these tests open it — the keyboard route to
// the click the checklist's own steps describe.

import (
	"image/color"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/airiclenz/apogee"
	"github.com/airiclenz/apogee/internal/judge"
	"github.com/airiclenz/apogee/internal/scheme"
	"github.com/airiclenz/apogee/internal/stubllm"
	"github.com/airiclenz/apogee/internal/tuitest"
)

// The prompts these tests send, and the wordings they assert on. The wordings are internal
// constants (toolview.go's interruptedSummary, sessions.go's progressSavedNote, agent.go's
// stepCapErrFormat, subagent.go's stepCapResultFormat) restated here because cmd/apogee cannot
// import them — which is the point: they are what the release checklist promises a human will read,
// so a rename over there has to fail here.
const (
	delegatePrompt  = "Delegate a survey of this workspace to a sub-agent."
	plainPrompt     = "Just answer this yourself: what is in the workspace?"
	capPrompt       = "Delegate the survey to a sub-agent."
	raisedCapPrompt = "Delegate it again with a raised cap in the call."
	outputCapPrompt = "Delegate the survey with an output file."
	// continuePrompt delegates the survey under a name of its own and has the parent continue it
	// from the capped result, inside the same Exchange (plan 2026-09-18 - 00, item 9): the fixture
	// answers that result by spelling `continue: "survey to continue"` back with a task and nothing
	// else.
	continuePrompt = "Delegate the survey and continue it."
	// childTask is the delegate's own instruction, and it is how a child's requests are told from
	// the parent's: every message of the child's conversation carries it and none of the parent's
	// does. The engine fold's request carries it too — its user message is the child's rendered
	// transcript — and is told apart by its system prompt instead (foldInstructionPhrase).
	childTask = "Read the workspace files one at a time"
	// foldInstructionPhrase is a phrase of the delegate-fold instruction
	// (internal/context/prompts/delegate-fold-instruction.txt), the system prompt of the one request
	// a capped child's run makes that is not the child's own: the engine's summary call over its
	// conversation, spent before the wrap-up Turn. childRequests and childToolMenus leave it out.
	foldInstructionPhrase = "summarizing the work of a sub-agent for the agent that delegated"
	interruptedCall       = "interrupted — the run did not finish"
	progressSaved         = "saved while a delegation was still running"
	resumedNote           = "resumed: "
	stepCapErrLead        = "delegate capped at its step cap (3 steps)"
	stepCapErrTail        = "raise delegate-max-steps"
	// stepCapSlot is what the CONVERSATION's own row says about a capped delegation — the outcome
	// slot internal/tui words from the result envelope the engine wrapped the partial answer in
	// (delegationVerdict). It is the parent-side half of the same fact stepCapErrLead is the
	// child-side half of, and the only place a reader who never opens the run meets it.
	stepCapSlot     = "capped at its step cap"
	childFinalWords = "The workspace holds a.txt and it says hello."
	// childReportWords is what the CAPPED child says in the one tool-less Turn the engine spends
	// asking it to sum up. It is deliberately not childFinalWords: a frame carrying one and not the
	// other is proof of which of the two runs — capped or unbounded — produced it.
	childReportWords = "Stopped short — I read a.txt and listed the workspace"
	// The continuation's three engine lines (internal/agent's continueLineFormat, the round-1 head
	// roundSummaryFormat spells for a capped first run, and continuationInstructionsHead) and the
	// CONTINUED child's own closing words — its report on the fresh cap, distinct from every capped
	// wording above.
	continueLine              = `[to continue this delegate: sub_agent with continue: "survey to continue"]`
	previousAttemptHead       = "[round 1 — engine summary]"
	continuationInstructions  = "[continuation instructions]"
	childContinuedWords       = "Survey finished on the continuation"
	childContinuedInstruction = "Carry on from the engine summary"
)

// ----------------------------------------------------------------------------
// T-03 — a delegation that was still running when the program died
// ----------------------------------------------------------------------------

// TestE2EDelegationRecordSurvivesAKill is T-03 steps 2–10 in process: a delegation is opened, a
// record reaches disk while its child is still working, the program is killed outright, and the
// reopened session says what actually happened to the work that was in flight.
//
// The kill is the program's context cancelled — the in-process half of ratified call 14. The other
// half, a real SIGKILL to a real pid, is TestE2EDelegationRecordSurvivesSIGKILL below.
func TestE2EDelegationRecordSurvivesAKill(t *testing.T) {
	t.Parallel()

	t.Run("a delegation still running reopens closed and noted", func(t *testing.T) {
		stub := stubllm.New(t, loadScript(t, "delegate-hang"))
		drv := tuitest.NewDriver(t, e2eSize)
		sess := launchTUI(t, drv, stub)

		// Step 2 — the delegation opens.
		submit(drv, delegatePrompt)
		drv.WaitText("Sub-agent")

		// Step 3 — a record is on disk WHILE the child is still working. Waiting for the hanging
		// request is what makes "still working" true rather than likely: the fixture's fourth
		// request is the one that is never answered, so from here until the kill the delegation
		// cannot possibly have finished.
		drv.WaitFor(func() bool { return len(stub.Requests()) >= 4 },
			tuitest.Awaiting("the child's second request, which the script never answers"))
		drv.WaitFor(func() bool { return len(sess.sessionRecords()) > 0 },
			tuitest.Awaiting("the progress save to reach the session store"))

		// Step 4 — the program dies where it stands.
		drv.Kill()

		// Steps 5 to 7 — reopen on the same home and restore the killed session from /sessions. The
		// replayed delegation is a settled group of one the default auto-collapse folds to its
		// `✦ Sub-agents (1)` header, so the group is opened onto its row first.
		next := restoreNewestSession(t, sess)
		openSubAgentsGroup(t, next, 1)

		// Step 8 — every call that was in flight is closed, and closed as what it was.
		flat := flatten(next.Frame().String())
		if !strings.Contains(flat, interruptedCall) {
			t.Errorf("no call in the reopened transcript reads %q:\n%s", interruptedCall, next.Frame())
		}
		// And nothing paints as running. The status line is the one surface that says a tool is in
		// flight — it carries the tool's own present participle (toolActivityVerb) — so a reopened
		// session that still claims to be delegating would say so there.
		for _, verb := range []string{"delegating", "reading"} {
			if strings.Contains(flat, verb) {
				t.Errorf("the reopened session still paints as %q:\n%s", verb, next.Frame())
			}
		}

		// Step 9 — the notes say which session came back and what became of the unfinished work.
		for _, want := range []string{resumedNote, progressSaved} {
			if !strings.Contains(flat, flatten(want)) {
				t.Errorf("the reopened transcript carries no %q note:\n%s", want, next.Frame())
			}
		}

		if err := sess.Quit(); err != nil {
			t.Fatalf("the reopened run returned %v; want a clean quit", err)
		}
	})

	// Step 10's edge: the same shape with nothing delegated. The note that names an unfinished
	// delegation must not appear on a session that never had one — a note that fires on every
	// resume says nothing.
	t.Run("a session with no delegation reopens with the resumed note alone", func(t *testing.T) {
		stub := stubllm.New(t, loadScript(t, "delegate-hang"))
		drv := tuitest.NewDriver(t, e2eSize)
		sess := launchTUI(t, drv, stub)

		submit(drv, plainPrompt)
		drv.WaitText("There is one file in the workspace")
		drv.WaitFor(func() bool { return len(sess.sessionRecords()) > 0 },
			tuitest.Awaiting("the answered exchange to reach the session store"))
		drv.Kill()

		next := restoreNewestSession(t, sess)

		flat := flatten(next.Frame().String())
		if !strings.Contains(flat, resumedNote) {
			t.Errorf("the reopened transcript carries no %q note:\n%s", resumedNote, next.Frame())
		}
		for _, unwanted := range []string{progressSaved, interruptedCall} {
			if strings.Contains(flat, flatten(unwanted)) {
				t.Errorf("a session that never delegated came back saying %q:\n%s", unwanted, next.Frame())
			}
		}

		if err := sess.Quit(); err != nil {
			t.Fatalf("the reopened run returned %v; want a clean quit", err)
		}
	})
}

// TestE2EDelegationRecordSurvivesSIGKILL is T-03 again through the SHIPPED BINARY, killed the way
// step 4 kills it: SIGKILL to a real pid, no teardown, no chance to save anything on the way out.
// That is the claim no in-process driver can make — a cancelled context still unwinds — and it is
// what proves the record on disk was written by the progress save rather than by a tidy exit.
func TestE2EDelegationRecordSurvivesSIGKILL(t *testing.T) {
	t.Parallel()

	// The claim is read off the delegation's own row, so auto-collapse, which folds the replayed
	// group of one to its `✦ Sub-agents (1)` header, is switched off; the relaunch reads the same
	// home.
	stub := stubllm.New(t, loadScript(t, "delegate-hang"))
	sess := launchPTYConfigured(t, stub, autoCollapseOffConfig)
	drv := sess.drv

	submit(drv, delegatePrompt)
	drv.WaitText("Sub-agent")
	drv.WaitFor(func() bool { return len(stub.Requests()) >= 4 },
		tuitest.Awaiting("the child's second request, which the script never answers"))
	drv.WaitFor(func() bool { return len(sessionRecordsIn(t, sess.Home())) > 0 },
		tuitest.Awaiting("the progress save to reach the session store"))

	drv.Kill()

	next := sess.Relaunch()
	next.WaitText("Send a message")
	submit(next, "/sessions")
	next.WaitText("⏎ resume")
	next.Press(tuitest.Enter)
	next.WaitText(interruptedCall)
	next.WaitQuiet(settled)

	flat := flatten(next.Frame().String())
	for _, want := range []string{interruptedCall, resumedNote, progressSaved} {
		if !strings.Contains(flat, flatten(want)) {
			t.Errorf("the reopened transcript carries no %q:\n%s", want, next.Frame())
		}
	}
	if code := next.Quit(); code != 0 {
		t.Errorf("the reopened binary exited %d; want 0", code)
	}
}

// ----------------------------------------------------------------------------
// T-04 — the delegate step cap
// ----------------------------------------------------------------------------

// TestE2EDelegationStepCap is T-04 steps 3–10: a child that would keep calling tools is stopped at
// the configured bound, the human is told once and told what raises it, and the parent is handed a
// clearly-labelled partial result rather than a failure.
func TestE2EDelegationStepCap(t *testing.T) {
	t.Parallel()

	t.Run("a capped child stops, says so, and hands back a labelled partial", func(t *testing.T) {
		stub := stubllm.New(t, loadScript(t, "delegate-cap"))
		drv := tuitest.NewDriver(t, e2eSize)
		sess := launchTUIConfigured(t, drv, stub, "delegate-max-steps: 3\n")
		awaitWindowNote(t, drv)

		// Steps 3 and 4 — the delegation opens and ends by itself, short of the four turns its
		// script would have run.
		submit(drv, capPrompt)
		drv.WaitText("The delegate handed back what it had.")
		waitIdle(drv)

		// The child asked exactly four times: the three working Turns the cap allows, plus the one
		// closing Turn the engine spends asking it to sum up. Its requests are the ones carrying
		// its task; the parent's and the title call's do not — and the engine's own fold of the
		// child's conversation, which echoes the task, is counted apart (engineFoldRequests).
		if got := childRequests(stub, childTask); got != 4 {
			t.Errorf("the child made %d requests; a cap of 3 turns allows 3 plus one wrap-up", got)
		}
		if got := engineFoldRequests(stub, childTask); got != 1 {
			t.Errorf("the engine folded the child's conversation %d times; a capped child is folded once, before its wrap-up", got)
		}
		// The wrap-up's menu is withdrawn down to ONE tool: write_file, once, so a capped child can
		// still save what it has (plan 2026-09-18 - 00, item 5) — three requests carried the full
		// menu, the fourth carried exactly that tool, and the child could never have run a fourth
		// working Turn on it. The scripted child spends the Turn on its report instead.
		if got := childToolMenus(stub, childTask); !slices.Equal(got, []bool{true, true, true, true}) {
			t.Errorf("the child's requests offered tools %v; want a menu on every request — the "+
				"wrap-up's being write_file alone", got)
		}
		if last := lastChildRequest(stub, childTask); len(last.Tools) != 1 || last.Tools[0] != "write_file" {
			t.Errorf("the wrap-up offered %v; want exactly write_file", last.Tools)
		}
		// And it never reached the turn where it would have spoken its own answer. The frame reads from
		// here to the golden below want the screen settled, not just the turn folded.
		drv.WaitQuiet(settled)
		if strings.Contains(drv.Frame().String(), childFinalWords) {
			t.Errorf("the child ran past its cap and answered:\n%s", drv.Frame())
		}

		// Step 6's parent-side half — the conversation's own row says the delegation was STOPPED
		// SHORT. Since a run collapses to that single row, it is the whole of what a reader who
		// never opens the child sees, so the partial-result envelope the engine wraps the answer in
		// has to reach it; a row reading "done" over a capped run would report a finish that never
		// happened. The delegation is a group of one the default auto-collapse folds to its
		// `✦ Sub-agents (1)` header once the wrap-up settles it, so the group is opened onto that
		// row first.
		openSubAgentsGroup(t, drv, 1)
		collapsed := drv.Frame()
		if _, _, ok := collapsed.Find("tool calls · " + stepCapSlot); !ok {
			t.Errorf("the conversation's row does not say the delegation was capped at its cap:\n%s", collapsed)
		}

		// Step 7 — the delegation is NOT painted as a failure. A step cap is a stop, not an error.
		// The row asked about is the head's own, found by the OUTCOME SLOT it ends with: the prompt
		// two rows above names the delegation too, and a search for its name would settle the
		// question against a line nobody was asking about. It is asked of the COLLAPSED row, which is
		// the shape a delegation wears in the conversation now that expanding one opens its run view
		// instead (ADR 0063).
		assertNoErrorTone(t, collapsed, "tool calls · "+stepCapSlot)

		// That row, byte for byte: the one surface of T-04 that is a RENDERING claim rather than a
		// wording one — what the head's slot says, and that the run behind it is elided to the single
		// line the conversation carries. Refresh it with
		// `go test ./cmd/apogee -run TestE2EDelegationStepCap -update`.
		tuitest.Golden(t, "t04-step-cap-block", collapsed, goldenRedactions(sess)...)

		openLastRun(drv)
		drv.WaitQuiet(settled)

		// Step 6 — the run view opens on the child's own conversation: the task it was handed, and
		// the work it got through before the cap stopped it.
		opened := drv.Frame()
		if !strings.Contains(flatten(opened.String()), flatten(childTask)) {
			t.Errorf("the run view does not open on the task the child was handed:\n%s", opened)
		}

		// Step 5 — one error line, naming the cap and the key that raises it. It stands at the END
		// of the child's run, past the bottom of a terminal the run overflows, so it is read by
		// scrolling rather than off one frame.
		flat := flatten(scrollTranscript(drv))
		for _, want := range []string{stepCapErrLead + " — asking it to sum up", stepCapErrTail} {
			if !strings.Contains(flat, flatten(want)) {
				t.Errorf("the transcript does not say %q:\n%s", want, flat)
			}
		}

		// And the report the child wrote in that tool-less Turn is what the run view ends on — the
		// point of spending the Turn at all. Without it the parent would be handed whatever the
		// child happened to narrate beside its last tool call.
		if !strings.Contains(flat, flatten(childReportWords)) {
			t.Errorf("the run view does not carry the capped child's closing report:\n%s", flat)
		}

		// Back out of the view first: inside one the prompt box addresses the child on screen
		// (ADR 0063), so the next prompt is one for the CONVERSATION and has to be typed there.
		drv.Press(tuitest.Esc)
		drv.WaitGone("← main ›") // the run view's crumb goes with the view
		waitIdle(drv)

		// Step 9's edge — a call may lower the bound and never raise it: max_steps: 50 still stops
		// at three, and the marker still names three.
		before := childRequests(stub, childTask)
		submit(drv, raisedCapPrompt)
		drv.WaitFor(func() bool {
			return childRequests(stub, childTask) >= before+4
		}, tuitest.Awaiting("the second delegation's three child turns and its wrap-up"))
		waitIdle(drv)
		if got := childRequests(stub, childTask); got != before+4 {
			t.Errorf("the second delegation made %d child requests; max_steps: 50 must not raise a "+
				"cap of 3, which allows 3 plus one wrap-up", got-before)
		}

		if err := sess.Quit(); err != nil {
			t.Fatalf("the run returned %v; want a clean quit", err)
		}
	})

	// The continuation (plan 2026-09-18 - 00, item 9): the capped result tells the parent the handle,
	// the parent spells it back through `continue` with a task and nothing else, and a FRESH child
	// opens on the retained task, the engine fold and those instructions — wearing the continued
	// delegation's name, on a fresh cap — and runs to a completed result.
	t.Run("a capped delegation is continued from its fold", func(t *testing.T) {
		stub := stubllm.New(t, loadScript(t, "delegate-cap"))
		drv := tuitest.NewDriver(t, e2eSize)
		sess := launchTUIConfigured(t, drv, stub, "delegate-max-steps: 3\n")

		submit(drv, continuePrompt)
		drv.WaitText("The delegate handed back what it had.")
		waitIdle(drv)

		// The capped result the parent read carries the handle as its last body line — the line
		// the fixture's continue turn is keyed on, so reaching the parent's wrap-up at all proves it
		// was read; this pins its exact spelling.
		if !anyRequestMentions(stub, continueLine) {
			t.Errorf("no request the parent made carries the continue line %q", continueLine)
		}

		// The continued child opened on the composed task — the retained task, the fold under its
		// head, the parent's instructions under theirs — and on nothing else: one request, no fold
		// of its own, because it finished on its first Turn.
		if got := childRequests(stub, continuationInstructions); got != 1 {
			t.Errorf("the continued child made %d requests; it finishes on its first Turn", got)
		}
		opening := lastChildRequest(stub, continuationInstructions)
		for _, want := range []string{childTask, previousAttemptHead, "Engine fold: the delegate read a.txt", childContinuedInstruction} {
			if !strings.Contains(opening.Messages[len(opening.Messages)-1].Content, want) {
				t.Errorf("the continued child's opening message lacks %q:\n%s", want, opening.Messages[len(opening.Messages)-1].Content)
			}
		}
		if got := engineFoldRequests(stub, childTask); got != 1 {
			t.Errorf("the engine folded %d times across both runs; only the capped run is folded", got)
		}

		// The conversation: a second run row, wearing the inherited name rather than the continue
		// call's task, and finished — not stopped short. The two runs come from successive replies
		// and group as one list, which the default auto-collapse folds once the wrap-up settles it,
		// so the group is opened onto its rows first.
		openSubAgentsGroup(t, drv, 2)
		collapsed := drv.Frame()
		if got := rowsContaining(collapsed, "survey to continue ✓"); got != 2 {
			t.Fatalf("the conversation carries %d run rows named survey, want the capped run's and the continued run's:\n%s", got, collapsed)
		}
		last := lastRowContaining(t, collapsed, "survey to continue ✓")
		if !strings.Contains(last, "done") || strings.Contains(last, stepCapSlot) {
			t.Errorf("the continued run's row reads %q, want it finished, not stopped short", last)
		}
		if strings.Contains(flatten(collapsed.String()), flatten(childContinuedInstruction)) {
			t.Errorf("the continued run wears the continue call's task instead of the inherited name:\n%s", collapsed)
		}

		openLastRun(drv)
		drv.WaitQuiet(settled)
		flat := flatten(scrollTranscript(drv))
		if !strings.Contains(flat, flatten(childContinuedWords)) {
			t.Errorf("the continued run's view does not carry its completed report:\n%s", flat)
		}
		drv.Press(tuitest.Esc)
		drv.WaitGone("← main ›") // the run view's crumb goes with the view
		waitIdle(drv)

		if err := sess.Quit(); err != nil {
			t.Fatalf("the run returned %v; want a clean quit", err)
		}
	})

	// The output_path variant (plan 2026-09-14 - 03, item 8): the same capped child, spawned with
	// the file it is expected to write. Its wrap-up keeps write_file for that one path, so the
	// file EXISTS after the run — under allow-edits, where an in-workspace write needs no gate —
	// and the wrap-up's menu is armed with exactly that tool, as the plain run's is; what the
	// path changes is the clause the directive ends on, and so which script turn the stub
	// answers with.
	t.Run("a capped child with an output path still writes it", func(t *testing.T) {
		stub := stubllm.New(t, loadScript(t, "delegate-cap"))
		drv := tuitest.NewDriver(t, e2eSize)
		sess := launchTUIConfigured(t, drv, stub, "delegate-max-steps: 3\nmode: allow-edits\n")

		submit(drv, outputCapPrompt)
		drv.WaitText("The delegate handed back what it had.")
		waitIdle(drv)

		if got := childRequests(stub, childTask); got != 4 {
			t.Errorf("the child made %d requests; a cap of 3 turns allows 3 plus one wrap-up", got)
		}
		if got := childToolMenus(stub, childTask); !slices.Equal(got, []bool{true, true, true, true}) {
			t.Errorf("the child's requests offered tools %v; want the wrap-up armed with write_file "+
				"for the output path", got)
		}
		last := lastChildRequest(stub, childTask)
		if len(last.Tools) != 1 || last.Tools[0] != "write_file" {
			t.Errorf("the wrap-up offered %v; want exactly write_file", last.Tools)
		}
		body, err := os.ReadFile(filepath.Join(sess.Workspace(), "survey.md"))
		if err != nil {
			t.Fatalf("the output file the capped child was told it may still write does not exist: %v", err)
		}
		if !strings.Contains(string(body), "a.txt says hello") {
			t.Errorf("survey.md = %q, want the child's scripted content", body)
		}

		if err := sess.Quit(); err != nil {
			t.Fatalf("the run returned %v; want a clean quit", err)
		}
	})

	// Step 10's edge — `delegate-max-steps: 0` is the documented spelling of "unbounded": the same
	// child now runs its whole script and ends on its own, with no cap marker anywhere.
	t.Run("an unbounded cap lets the child finish", func(t *testing.T) {
		stub := stubllm.New(t, loadScript(t, "delegate-cap"))
		drv := tuitest.NewDriver(t, e2eSize)
		sess := launchTUIConfigured(t, drv, stub, "delegate-max-steps: 0\n")

		submit(drv, capPrompt)
		drv.WaitText("The delegate handed back what it had.")
		waitIdle(drv)

		if got := childRequests(stub, childTask); got != 4 {
			t.Errorf("the child made %d requests; unbounded, its script runs four turns", got)
		}
		// The settled group of one is folded; opened, the block cursor's last stop is the run's row.
		openSubAgentsGroup(t, drv, 1)
		openLastRun(drv)
		drv.WaitQuiet(settled)
		flat := flatten(scrollTranscript(drv))
		if !strings.Contains(flat, flatten(childFinalWords)) {
			t.Errorf("the uncapped child never got to answer:\n%s", flat)
		}
		// childReportWords is the capped run's wording and only its own: an unbounded child is never
		// asked to sum up, so a frame carrying it would mean a cap fired where none was set.
		// The needle is flattened like the haystack: flat holds the frame with every run of
		// whitespace collapsed, so a needle the renderer would have wrapped — childReportWords is
		// long enough to — could never match its raw form, and the check would pass vacuously.
		for _, unwanted := range []string{"step cap", "delegate-max-steps", childReportWords} {
			if strings.Contains(flat, flatten(unwanted)) {
				t.Errorf("an unbounded delegation still mentions %q:\n%s", unwanted, flat)
			}
		}

		if err := sess.Quit(); err != nil {
			t.Fatalf("the run returned %v; want a clean quit", err)
		}
	})
}

// TestJudgeDelegationStepCap puts T-04's own oracles to the judge over the block a human would have
// read. It is the judgement half the checklist called manual — "whether the partial marker reads
// sensibly to a human, which no assertion makes" — and it is binding wherever the gate is set.
func TestJudgeDelegationStepCap(t *testing.T) {
	t.Parallel()

	if !judge.Enabled() {
		judge.Skip(t)
		return
	}

	stub := stubllm.New(t, loadScript(t, "delegate-cap"))
	drv := tuitest.NewDriver(t, e2eSize)
	sess := launchTUIConfigured(t, drv, stub, "delegate-max-steps: 3\n")

	submit(drv, capPrompt)
	drv.WaitText("The delegate handed back what it had.")
	// The settled group of one is folded; opened, the block cursor's last stop is the run's row.
	openSubAgentsGroup(t, drv, 1)
	openLastRun(drv)
	drv.WaitQuiet(settled)

	tones := schemeTones()
	judge.Require(t, t.Context(), judge.Rubric{
		Item: "T-04",
		Claim: "the expanded delegation block tells a human the delegate was capped at its step " +
			"cap and that what came back is partial, without reading as a failure",
		PassWhen: "the capped delegation ends at the configured number of steps, the human sees one " +
			"error line naming the cap and the key that raises it, and the parent receives a " +
			"clearly-labelled partial result rather than a failure or a silent truncation.",
		FailsIf: "the child runs past the cap; the parent's result is marked an error / painted " +
			"red; the marker text is missing so the partial text poses as the answer; " +
			"max_steps: 50 raises the cap above 3; delegate-max-steps: 0 still caps; or the MAIN " +
			"conversation (not a delegate) ever hits a cap.",
		Extra: []string{
			"The configured cap is 3 steps.",
			"Colour is tagged: ⟨error⟩…⟨/error⟩ is the scheme's failure tone. Rule on whether the " +
				"delegation reads as a failure from those tags, not from the wording alone.",
			"Rule ONLY on what this frame shows. The max_steps and unbounded edges are settled by " +
				"other tests and no frame here is evidence about them.",
		},
	}, judge.FrameArtifact("the expanded delegation block", drv.Frame(), true, tones...))

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// ----------------------------------------------------------------------------
// The delegate report block on the wire
// ----------------------------------------------------------------------------

// The prompts delegate-report.yaml answers and the wording the run is waited on. The BLOCK itself
// is never spelled here: cmd/apogee is package main and cannot import internal/agent, so the
// assertion reads the engine's own constant through the root facade — seatFallbackNoteText
// (e2e_seat_test.go) is the idiom, and a copy retyped into a fixture would go on passing after the
// engine's text had changed.
const (
	reportPrompt = "Delegate the report survey to a sub-agent."
	// reportChildTask is the delegate's own instruction, and it is how a child's requests are told
	// from the parent's: every message of the child's conversation carries it, and the parent holds
	// it inside a tool CALL rather than in message content.
	reportChildTask = "Survey the workspace and report what you found"
	reportWrapUp    = "The delegate reported back."
	// reportStandingPrompt pins this run's own system prompt so the announced surface under
	// assertion is the delegate block and not the embedded default's wording: since ADR 0064 a
	// config naming no prompt resolves the default template, which is free to be reworded.
	// announcedStandingPrompt (e2e_announced_test.go) is the same move.
	reportStandingPrompt = "system-prompt-text: |\n  You are apogee, a terminal coding agent.\n"
)

// TestE2EDelegationChildCarriesTheReportBlock pins the delegate report block as an ANNOUNCED
// surface: in a real run, through the real composition, the request a DELEGATED agent is asked on
// carries the engine's block verbatim and the parent's request does not.
//
// The block is what tells a child that its final reply is the only thing its parent receives, so it
// is worth nothing unless it is actually on the child's wire. Every other test of it lives inside
// internal/agent, where standingSystem can be called directly; this one asks the question the way a
// user meets it — one conversation, one delegation, and the request log the upstream kept.
func TestE2EDelegationChildCarriesTheReportBlock(t *testing.T) {
	t.Parallel()

	stub := stubllm.New(t, loadScript(t, "delegate-report"))
	drv := tuitest.NewDriver(t, e2eSize)
	sess := launchTUIConfigured(t, drv, stub, reportStandingPrompt)

	// The delegation runs and its result reaches the parent. The wrap-up turn is keyed on the
	// sub_agent tool result, so a frame carrying it is a delegation that came back — the third of
	// this case's three claims, and the one that keeps the two below from passing over a run that
	// never delegated at all.
	submit(drv, reportPrompt)
	drv.WaitText(reportWrapUp)
	waitIdle(drv)

	// Every request the run made, split by whose conversation it belongs to. The child's carry the
	// block exactly once — a second copy would mean it is being composed per Turn instead of
	// standing — and nothing else carries it at all.
	var children, parents int
	for _, req := range stub.Requests() {
		system := seatSystemText(req)
		blocks := strings.Count(system, apogee.DelegateReportBlock)
		if requestCarriesTask(req, reportChildTask) {
			children++
			if blocks != 1 {
				t.Errorf("the child's request %d carries the delegate report block %d times; want "+
					"exactly one:\n%s", req.N, blocks, system)
			}
			continue
		}
		parents++
		if blocks != 0 {
			t.Errorf("request %d belongs to no delegate and still carries the delegate report "+
				"block:\n%s", req.N, system)
		}
	}
	if children == 0 {
		t.Fatalf("no request carried the delegate's task %q; the delegation never reached the "+
			"upstream", reportChildTask)
	}
	if parents == 0 {
		t.Fatalf("every request carried the delegate's task; there is no parent side left for the " +
			"block to be absent from")
	}

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// ----------------------------------------------------------------------------
// The `tools` roster on the child's wire
// ----------------------------------------------------------------------------

// The prompt delegate-roster.yaml answers, the child's task, and the wording the run is waited on.
const (
	rosterPrompt    = "Delegate a read-only survey to a sub-agent."
	rosterChildTask = "Survey the workspace without changing anything in it"
	rosterWrapUp    = "The read-only delegate reported back."
)

// TestE2EDelegateReadOnlyRosterReachesTheChild pins the `tools: "read-only"` ask as an ANNOUNCED
// surface: in a real run, through the real default registry, the tool menu a delegate asked for
// under that keyword carries no writer, no terminal and neither human-seat tool — and it still
// carries the read tools, so the narrowing is a roster and not an empty menu. The parent's own
// requests keep the full menu: the ask narrows the child, never the session (plan 2026-09-14 - 03,
// item 5).
func TestE2EDelegateReadOnlyRosterReachesTheChild(t *testing.T) {
	t.Parallel()

	stub := stubllm.New(t, loadScript(t, "delegate-roster"))
	drv := tuitest.NewDriver(t, e2eSize)
	sess := launchTUI(t, drv, stub)

	submit(drv, rosterPrompt)
	drv.WaitText(rosterWrapUp)
	waitIdle(drv)

	// Every request the child made carried the menu; the working Turns all offered one, and none
	// of them offered anything Plan mode could not run on every target.
	if got := childRequests(stub, rosterChildTask); got != 2 {
		t.Fatalf("the child made %d requests; want its read Turn and its report", got)
	}
	if got := childToolMenus(stub, rosterChildTask); !slices.Equal(got, []bool{true, true}) {
		t.Fatalf("the child's requests offered tools %v; want a menu on both", got)
	}
	forbidden := []string{"write_file", "edit_existing_file", "single_find_and_replace", "multi_find_and_replace",
		"copy_file", "move_file", "delete_file", "terminal", "python_exec", "ask_user", "present_document", "sub_agent"}
	var parents int
	for _, req := range stub.Requests() {
		if !requestCarriesTask(req, rosterChildTask) {
			parents++
			continue
		}
		for _, name := range forbidden {
			if slices.Contains(req.Tools, name) {
				t.Errorf("the read-only child's request %d offered %s: %v", req.N, name, req.Tools)
			}
		}
		for _, name := range []string{"read_file", "list_dir", "grep"} {
			if !slices.Contains(req.Tools, name) {
				t.Errorf("the read-only child's request %d lost %s; the roster is a floor, not an empty menu: %v",
					req.N, name, req.Tools)
			}
		}
	}
	if parents == 0 {
		t.Fatal("every request carried the delegate's task; there is no parent side left to compare")
	}

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// requestCarriesTask reports whether req belongs to the conversation a delegate was handed the task
// in. It is [childRequests]' discrimination asked of ONE request, for a case that needs the requests
// themselves rather than a count of them. The engine fold's request carries the task too (its user
// message is the child's rendered transcript) and is NOT the child's: isEngineFold tells it apart.
func requestCarriesTask(req stubllm.Request, task string) bool {
	if isEngineFold(req) {
		return false
	}
	for _, msg := range req.Messages {
		if strings.Contains(msg.Content, task) {
			return true
		}
	}
	return false
}

// isEngineFold reports whether req is the engine's fold of a capped delegate's conversation — the
// one request in a capped run whose system prompt is the delegate-fold instruction rather than the
// child's own.
func isEngineFold(req stubllm.Request) bool {
	for _, msg := range req.Messages {
		if msg.Role == "system" && strings.Contains(msg.Content, foldInstructionPhrase) {
			return true
		}
	}
	return false
}

// anyRequestMentions reports whether any message of any request the stub answered carries text.
func anyRequestMentions(stub *stubllm.Server, text string) bool {
	for _, req := range stub.Requests() {
		for _, msg := range req.Messages {
			if strings.Contains(msg.Content, text) {
				return true
			}
		}
	}
	return false
}

// lastRowContaining is the LAST row of f holding want, failing the test with the whole frame when
// no row does — the second run's row, where a conversation carries two runs of one name.
func lastRowContaining(t *testing.T, f tuitest.Frame, want string) string {
	t.Helper()

	last := ""
	for _, row := range f.Rows() {
		if strings.Contains(row, want) {
			last = row
		}
	}
	if last == "" {
		t.Fatalf("no row carries %q:\n%s", want, f)
	}
	return last
}

// engineFoldRequests counts the engine-fold requests made over a child's conversation — the ones
// carrying task that requestCarriesTask leaves out.
func engineFoldRequests(stub *stubllm.Server, task string) int {
	n := 0
	for _, req := range stub.Requests() {
		if !isEngineFold(req) {
			continue
		}
		for _, msg := range req.Messages {
			if strings.Contains(msg.Content, task) {
				n++
				break
			}
		}
	}
	return n
}

// ----------------------------------------------------------------------------
// The helpers
// ----------------------------------------------------------------------------

// restoreNewestSession reopens apogee on the same home and restores the top row of /sessions — the
// killed run, since the browser lists newest first and the fresh session has said nothing yet. It
// returns the driver the restored session is being typed into.
func restoreNewestSession(t *testing.T, sess *e2eSession) *tuitest.Driver {
	t.Helper()

	next := sess.Relaunch()
	next.WaitText("Send a message")
	// Every caller's restored frame shows the unknown-window line, and it must land before the
	// /sessions submit: after the resume, replaceFirstContactLines re-places the line the relaunch's
	// first beat put up, so a wait once this helper returns would prove nothing.
	awaitWindowNote(t, next)
	submit(next, "/sessions")
	next.WaitText("⏎ resume")
	next.Press(tuitest.Enter)
	next.WaitText(resumedNote)
	next.WaitQuiet(settled)
	return next
}

// sessionRecordsIn lists the records a home's session store holds. It takes the HOME rather than a
// session so both drivers can ask it: [e2eSession.sessionRecords] is the in-process form and a
// ptySession has no twin. A store that does not exist yet is no records, not an error — a run that
// has saved nothing has an empty store by definition. Only `.json` entries are records: the
// live-instance hold's `<id>.lock` lands beside a record before its first Save does, and a wait for
// the record must not be satisfied by the lock.
func sessionRecordsIn(t *testing.T, home string) []os.DirEntry {
	t.Helper()

	entries, err := os.ReadDir(filepath.Join(home, "sessions"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("read the session store: %v", err)
	}
	records := make([]os.DirEntry, 0, len(entries))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") {
			records = append(records, e)
		}
	}
	return records
}

// goldenRedactions are [e2eSession.Redactions] with the footer's whole tail past the model cell
// and its whole workspace row replaced first.
//
// The session's own redactions replace the workspace path where it appears WHOLE, and the footer
// does not show it whole: it composes each row TO the width it has (footerFit), so a long enough
// temp path is middle-elided or dropped rather than shown, and what stands beside it is whatever the
// fit could seat. How long a temp path is, and therefore how much of the workspace row survives,
// is a fact about the machine and not about the block this golden is of — so that row goes whole
// ([footerWorkspaceRedaction]), and the upstream row's tail goes too, anchored at the MODEL, so a
// golden recorded on one box reads on another.
//
// They go FIRST because the session's redactions would otherwise rewrite the very path the
// workspace row would be matched by.
func goldenRedactions(sess *e2eSession) []tuitest.Redaction {
	cell := glyphFooterSeparator + " " + sess.stub.Model
	return append([]tuitest.Redaction{
		tuitest.Redact(regexp.QuoteMeta(cell)+".*", cell+" <footer tail>"),
		footerWorkspaceRedaction(),
	}, sess.Redactions()...)
}

// footerWorkspaceRedaction replaces the footer's workspace row whole: under the default two-row
// `ui.footer.rows` it is the row directly above the ▁ hairline that closes the screen, and every
// fact on it — the temp workdir and how much of it the fit could seat, the git state, the spend —
// is the machine's rather than the frame's.
func footerWorkspaceRedaction() tuitest.Redaction {
	return tuitest.Redact(`(?m)^.*\n(`+glyphBottomHairline+`+)$`, "  <footer workspace row>\n$1")
}

// childRequests counts the requests the stub answered that carry task in one of their messages —
// the delegate's own conversation, told apart from the parent's by the task it was given and from
// the engine fold's request by its system prompt (requestCarriesTask).
func childRequests(stub *stubllm.Server, task string) int {
	n := 0
	for _, req := range stub.Requests() {
		if requestCarriesTask(req, task) {
			n++
		}
	}
	return n
}

// childToolMenus reports, for each of the child's requests in order, whether it offered a tool menu
// at all. A capped delegate's last request is the one the engine spends on its closing report,
// whose menu is withdrawn down to write_file alone where the child holds it and its mode admits a
// write — so under the default registry the run reads true on every request, and lastChildRequest
// is what tells the wrap-up's one-tool menu from a working Turn's. The engine fold's request —
// tool-less — is not the child's and is left out (requestCarriesTask).
func childToolMenus(stub *stubllm.Server, task string) []bool {
	var armed []bool
	for _, req := range stub.Requests() {
		if requestCarriesTask(req, task) {
			armed = append(armed, len(req.Tools) > 0)
		}
	}
	return armed
}

// lastChildRequest is the last request the stub answered that carries the child's task — a capped
// delegate's wrap-up request — or the stub's last request when none does.
func lastChildRequest(stub *stubllm.Server, task string) stubllm.Request {
	reqs := stub.Requests()
	last := reqs[len(reqs)-1]
	for _, req := range reqs {
		if requestCarriesTask(req, task) {
			last = req
		}
	}
	return last
}

// assertNoErrorTone fails when the row carrying marker holds any cell painted in the colour
// scheme's error role. It is the automated form of T-04 step 7's "look at how the block is
// painted": design call 11 of the tool-layout work makes that red the ONLY failure marking — no
// glyph, no coloured header — so a row without it is a row that does not read as a failure.
//
// marker names the row, and it is worth choosing one that only the row in question can hold.
func assertNoErrorTone(t *testing.T, f tuitest.Frame, marker string) {
	t.Helper()

	_, y, ok := f.Find(marker)
	if !ok {
		t.Fatalf("no row of the frame holds %q:\n%s", marker, f)
	}
	want := mustColor(t, scheme.Default().Error)
	for _, run := range f.StyleRuns(y) {
		if tuitest.SameColor(run.Style.FG, want) {
			t.Errorf("the delegation's row is painted in the scheme's error tone at column %d (%q):\n%s",
				run.X, run.Text, f)
		}
	}
}

// schemeTones names the colours a judged frame is tagged with, so a rubric can say "painted red"
// and mean the scheme's own failure role rather than any red.
func schemeTones() []judge.Tone {
	s := scheme.Default()
	out := make([]judge.Tone, 0, 3)
	for _, tone := range []struct {
		name string
		hex  string
	}{{"error", s.Error}, {"success", s.Success}, {"warning", s.Warning}} {
		if c, ok := parseHexColor(tone.hex); ok {
			out = append(out, judge.Tone{Name: tone.name, Color: c})
		}
	}
	return out
}

// mustColor parses a scheme's "#rrggbb" value, failing the test when it cannot.
func mustColor(t *testing.T, hex string) color.Color {
	t.Helper()

	c, ok := parseHexColor(hex)
	if !ok {
		t.Fatalf("the colour scheme's value %q is not #rrggbb", hex)
	}
	return c
}

// parseHexColor turns a scheme's "#rrggbb" into a colour. The driver runs the program at a
// true-colour profile, so a role's hex is exactly the RGB the emulator ends up holding and a
// comparison against it is a comparison against the scheme rather than against a rendering.
func parseHexColor(hex string) (color.Color, bool) {
	if len(hex) != 7 || hex[0] != '#' {
		return nil, false
	}
	var rgb [3]uint8
	for i := range rgb {
		v, err := strconv.ParseUint(hex[1+i*2:3+i*2], 16, 8)
		if err != nil {
			return nil, false
		}
		rgb[i] = uint8(v)
	}
	return color.RGBA{R: rgb[0], G: rgb[1], B: rgb[2], A: 0xff}, true
}
