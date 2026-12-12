package main

// The task list end to end (ADR 0072): the model writes its checklist down with task_list, and the
// list is re-rendered into the standing system content of every request that follows — including the
// requests of a session that was quit and resumed with `--continue` — or, under
// `stable-system-message`, onto every request's tail instead.
//
// Every seam below this is pinned one layer down — the list and its render in internal/tasklist, the
// tool in internal/tools, the block's composition in internal/agent, the card in internal/tui. None
// of them proves the ROPE, and the rope is the whole point of the feature: a block composed onto a
// message nobody sends, or a list held somewhere a snapshot never reads, would pass every one of
// those and still leave a long run with no idea what is left. So this run asks the question the way
// the model meets it — what did the upstream actually RECEIVE — and asks it twice, once inside the
// session that wrote the list and once inside the session that restored it.

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/airiclenz/apogee"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/stubllm"
	"github.com/airiclenz/apogee/internal/tuitest"
)

// The prompts tasklist.yaml answers and the wording each run is waited on. The BLOCK's own header is
// never spelled here: cmd/apogee is package main and cannot import internal/agent, so the fence
// comes off the root facade (apogee.TaskListFence) the way seatFallbackNoteText and
// apogee.DelegateReportBlock do — a copy retyped into a test goes on passing after the engine's text
// has changed.
const (
	taskListPrompt = "Plan the parser work and write it down."
	taskListWrapUp = "The list is written down."
	// taskListResumePrompt is sent AFTER the `--continue` relaunch. A resumed session issues no
	// request until it is asked something, so without a second prompt there is no wire to look at.
	taskListResumePrompt = "What is still open?"
	taskListResumeReply  = "Two tasks are still open."
	// taskListDoneRow is the exact row internal/tasklist renders for the one finished task in the
	// fixture's call — marker and text, as the model reads it. Asserting the ROW rather than the
	// task's words is what makes this a claim about the render reaching the wire rather than about
	// the fixture's own spelling surviving a round trip.
	taskListDoneRow = "[✔] wire the parser seam"
	// taskListCardLabel is the presenter's own label for a task_list call (internal/tui's
	// toolRegistry), so a frame carrying it is a call that was PRESENTED rather than merely made.
	taskListCardLabel = "Tasks"
	// taskListStandingPrompt pins this run's own system prompt, for reportStandingPrompt's reason:
	// the block rides along on standing content that already exists, so a run whose prompt is the
	// embedded default would be asserting against wording the default is free to change.
	taskListStandingPrompt = "system-prompt-text: |\n  You are apogee, a terminal coding agent.\n"
	// The card's two headers, as the frame spells them: the count is the fixture's one done task of
	// three, and the glyph is the fold — ▼ open on its rows, ▶ folded to the header alone.
	taskListCardOpen   = "✦ Tasks (1/3) ▼"
	taskListCardFolded = "✦ Tasks (1/3) ▶"
	// taskListFoldedConfig is the config line that starts every task-list card folded.
	taskListFoldedConfig = "ui:\n  task-list-open: false\n"
	// taskListStableConfig turns `stable-system-message` on, moving the list to the request's tail.
	taskListStableConfig = "stable-system-message: true\n"
	// taskListTailFence is the header of the engine note the list rides the tail in under
	// `stable-system-message` (topic `task list`).
	taskListTailFence = domain.EngineNoteFencePrefix + "task list]"
)

// TestE2ETaskListReachesTheWireAndSurvivesAResume drives one session that writes a three-task list,
// checks the block on the request that follows the call, quits, resumes the same session with
// `--continue`, and checks the block again on the request the resumed session's first prompt makes.
func TestE2ETaskListReachesTheWireAndSurvivesAResume(t *testing.T) {
	t.Parallel()

	written, resumed := taskListSessionRequests(t, taskListStandingPrompt)
	assertCarriesTheTaskList(t, written, "the request following the task_list result")
	assertCarriesTheTaskList(t, resumed, "the resumed session's request")
}

// TestE2ETaskListRidesTheTailUnderStableSystem is the `stable-system-message` twin: the same session
// and resume, with the key on. No request carries the list in its system content; the request after
// the call carries it as an engine note on the tail, and the resumed session's request carries it in
// a non-system message ahead of the prompt.
func TestE2ETaskListRidesTheTailUnderStableSystem(t *testing.T) {
	t.Parallel()

	written, resumed := taskListSessionRequests(t, taskListStandingPrompt+taskListStableConfig)
	for _, req := range []stubllm.Request{written, resumed} {
		if system := seatSystemText(req); strings.Contains(system, apogee.TaskListFence) {
			t.Errorf("request %d carries the task list in its system content with the key on:\n%s", req.N, system)
		}
	}
	if tail := written.Messages[len(written.Messages)-1]; !strings.Contains(tail.Content, taskListTailFence) {
		t.Errorf("the request following the task_list result (request %d) carries no %q note on its tail:\n%s",
			written.N, taskListTailFence, tail.Content)
	}

	prompt := len(resumed.Messages) - 1
	at := slices.IndexFunc(resumed.Messages[:prompt], func(m stubllm.Message) bool {
		return m.Role != "system" && strings.Contains(m.Content, taskListTailFence) &&
			strings.Contains(m.Content, apogee.TaskListFence) && strings.Contains(m.Content, taskListDoneRow)
	})
	if at < 0 {
		t.Errorf("the resumed session's request (request %d) carries no task list note ahead of the prompt: %+v",
			resumed.N, resumed.Messages)
	}
}

// taskListSessionRequests drives one session configured with extraConfig that writes a three-task
// list, quits, resumes it with `--continue` and asks it something, and returns the request that
// followed the task_list result and the resumed session's request.
func taskListSessionRequests(t *testing.T, extraConfig string) (written, resumed stubllm.Request) {
	t.Helper()

	stub := stubllm.New(t, loadScript(t, "tasklist"))
	drv := tuitest.NewDriver(t, e2eSize)
	sess := launchTUIConfigured(t, drv, stub, extraConfig)

	// The call is made, presented, and answered. The wrap-up turn is keyed on the task_list tool
	// result, so a frame carrying it is a list that actually reached the engine — which is what
	// keeps the block assertions from passing over a run that never called the tool.
	submit(drv, taskListPrompt)
	drv.WaitText(taskListCardLabel)
	drv.WaitText(taskListWrapUp)
	awaitRecorded(t, drv, sess.Home(), taskListWrapUp)

	written = taskListRequestAfterAResult(t, stub.Requests())

	// The resume. The session record is written on the way out, so the run has to END before it can
	// be reopened — and the reopened run is asked something, because a session that is merely
	// restored sends nothing at all.
	if err := sess.Quit(); err != nil {
		t.Fatalf("the first run returned %v; want a clean quit", err)
	}
	before := len(stub.Requests())

	next := sess.RelaunchWith("--continue")
	next.WaitText("Send a message")
	submit(next, taskListResumePrompt)
	next.WaitText(taskListResumeReply)
	waitIdle(next)

	resumed = taskListRequestCarrying(t, stub.Requests()[before:], taskListResumePrompt)

	stub.AssertConsumed(t)
	if err := sess.Quit(); err != nil {
		t.Fatalf("the resumed run returned %v; want a clean quit", err)
	}
	return written, resumed
}

// assertCarriesTheTaskList fails t unless req's system content holds the block's fence and the
// rendered done row. The two are asserted together on purpose: a fence with no row is a header the
// engine composed over an empty list, and a row with no fence is text that reached the model without
// the sentence telling it whose list it is.
func assertCarriesTheTaskList(t *testing.T, req stubllm.Request, what string) {
	t.Helper()

	system := seatSystemText(req)
	if !strings.Contains(system, apogee.TaskListFence) {
		t.Errorf("%s (request %d) carries no task list block — no %q in its system content:\n%s",
			what, req.N, apogee.TaskListFence, system)
	}
	if !strings.Contains(system, taskListDoneRow) {
		t.Errorf("%s (request %d) carries no %q row; the list did not reach the wire as rendered:\n%s",
			what, req.N, taskListDoneRow, system)
	}
}

// taskListRequestAfterAResult is the first request whose last message is a tool RESULT — the round
// apogee makes once the call has run, and so the first one whose standing content could carry the
// list the call just wrote.
func taskListRequestAfterAResult(t *testing.T, reqs []stubllm.Request) stubllm.Request {
	t.Helper()

	for _, req := range reqs {
		if len(req.Messages) == 0 {
			continue
		}
		if req.Messages[len(req.Messages)-1].ToolCallID != "" {
			return req
		}
	}
	t.Fatalf("no request carried a tool result; the run made %d requests and none of them followed "+
		"a call", len(reqs))
	return stubllm.Request{}
}

// taskListRequestCarrying is the first request whose last message is the given prompt — how the
// resumed session's own round is told from the title call and from anything a Mechanism asked.
func taskListRequestCarrying(t *testing.T, reqs []stubllm.Request, prompt string) stubllm.Request {
	t.Helper()

	for _, req := range reqs {
		if len(req.Messages) == 0 {
			continue
		}
		if strings.Contains(req.Messages[len(req.Messages)-1].Content, prompt) {
			return req
		}
	}
	t.Fatalf("no request of the resumed session ended on %q; it made %d requests", prompt, len(reqs))
	return stubllm.Request{}
}

// TestE2ETaskListFoldFollowsTheConfigKey drives the card's fold from the FILE (item 4 of plan
// "2026-09-14 - 00"): with `ui.task-list-open: false` in the home's config.yaml the card's first
// paint is its counted header alone, `✦ Tasks (1/3) ▶`, with no task row beneath it; with the
// default it opens on its rows under a ▼. The row is asserted through the driven frame rather than
// the renderer's own test because the key crosses three seams to get there — the config resolve,
// the composition root's inversion onto tui.Options, and the transcript's seed — and only the
// binary proves the rope.
func TestE2ETaskListFoldFollowsTheConfigKey(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		config string
		header string
		rows   bool // whether the done row is painted under the header
	}{
		{name: "the default opens the card on its rows", config: "", header: taskListCardOpen, rows: true},
		{name: "task-list-open: false folds it to its header", config: taskListFoldedConfig, header: taskListCardFolded},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			stub := stubllm.New(t, loadScript(t, "tasklist"))
			drv := tuitest.NewDriver(t, e2eSize)
			sess := launchTUIConfigured(t, drv, stub, taskListStandingPrompt+tc.config)

			submit(drv, taskListPrompt)
			drv.WaitText(taskListWrapUp)
			drv.WaitQuiet(settled)

			frame := drv.Frame().String()
			if !strings.Contains(frame, tc.header) {
				t.Errorf("the frame carries no %q header:\n%s", tc.header, frame)
			}
			if got := strings.Contains(frame, taskListDoneRow); got != tc.rows {
				t.Errorf("the frame paints the %q row: %v, want %v:\n%s", taskListDoneRow, got, tc.rows, frame)
			}
			if err := sess.Quit(); err != nil {
				t.Fatalf("the run returned %v; want a clean quit", err)
			}
		})
	}
}

// TestE2ETaskListFoldIsRememberedAcrossAResume is the write-back half of the same item: a click on
// the open card folds it, and the fold is recorded in the home's config.yaml as
// `task-list-open: false` with no note in the transcript — so the session resumed with `--continue`
// paints the replayed card folded, per the file rather than per the record (block state is never
// persisted). It is the one `ui:` key the program writes as well as reads (ADR 0035 addendum).
func TestE2ETaskListFoldIsRememberedAcrossAResume(t *testing.T) {
	t.Parallel()

	stub := stubllm.New(t, loadScript(t, "tasklist"))
	drv := tuitest.NewDriver(t, e2eSize)
	sess := launchTUIConfigured(t, drv, stub, taskListStandingPrompt)

	submit(drv, taskListPrompt)
	drv.WaitText(taskListWrapUp)
	drv.WaitQuiet(settled)
	x, y, ok := drv.Frame().Find(taskListCardOpen)
	if !ok {
		t.Fatalf("the frame carries no open %q header to click:\n%s", taskListCardOpen, drv.Frame())
	}

	click(drv, x, y)

	drv.WaitText(taskListCardFolded)
	drv.WaitGone(taskListDoneRow)
	awaitConfigCarries(t, drv, sess.Home(), "task-list-open: false")
	// The only sentence the fold can ever say names its key (`task-list-open: not saved: …`), and
	// a landed write says nothing at all.
	if frame := drv.Frame().String(); strings.Contains(frame, "task-list-open") {
		t.Errorf("the fold left a note on the transcript; a landed write is silent:\n%s", frame)
	}
	cfg, err := os.ReadFile(filepath.Join(sess.Home(), "config.yaml"))
	if err != nil {
		t.Fatalf("read the home's config.yaml: %v", err)
	}
	if !strings.Contains(string(cfg), "task-list-open: false") {
		t.Errorf("config.yaml does not carry `task-list-open: false` after the fold:\n%s", cfg)
	}
	if err := sess.Quit(); err != nil {
		t.Fatalf("the first run returned %v; want a clean quit", err)
	}

	next := sess.RelaunchWith("--continue")
	next.WaitText("Send a message")
	next.WaitText(taskListCardFolded)
	next.WaitQuiet(settled)

	if frame := next.Frame().String(); strings.Contains(frame, taskListDoneRow) {
		t.Errorf("the resumed card paints its rows; the file says folded:\n%s", frame)
	}
	if err := sess.Quit(); err != nil {
		t.Fatalf("the resumed run returned %v; want a clean quit", err)
	}
}
