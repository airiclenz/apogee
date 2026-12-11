package tui

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/skills"
	"github.com/airiclenz/apogee/internal/workflow"
)

// ----------------------------------------------------------------------------
// The /workflows view (workflows.go)
// ----------------------------------------------------------------------------

// testWorkflowKey is an item key of the store's own shape: a SHA-256 in lower-case hex.
var testWorkflowKey = strings.Repeat("a1", 32)

// workflowsFixture writes one workflow folder to a temp scratch dir — a fan-out stage with a finished
// item (its output file and its conversation saved) and a running one, then a script stage whose
// one line runs no child — and returns the listing Engine.Workflows would read of it.
func workflowsFixture(t *testing.T) []workflow.Info {
	t.Helper()
	store, err := workflow.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	plan := workflow.Plan{Name: "audit", Stages: []workflow.Stage{
		{Name: "find", Kind: workflow.StageFanout, Task: "look at {item}"},
		{Name: "flags", Kind: workflow.StageScript, Run: "true"},
	}}
	status, err := store.Create(plan, "hash", time.Date(2026, 9, 28, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	status.Phase = workflow.PhaseRunning
	status.Stages[0].Phase = workflow.PhaseRunning
	status.Stages[0].Items = []workflow.ItemStatus{
		{Key: testWorkflowKey, Label: "internal/a.go", Phase: workflow.PhaseDone, Receipt: &workflow.Receipt{
			Status: workflow.StatusOK, Summary: "found it", Fields: map[string]any{"findings": 2},
		}},
		{Key: strings.Repeat("b2", 32), Label: "internal/b.go", Phase: workflow.PhaseRunning},
	}
	status.Stages[1].Items = []workflow.ItemStatus{
		{Label: "flags", Phase: workflow.PhaseDone, Receipt: &workflow.Receipt{Status: workflow.StatusOK, Summary: "ran"}},
	}
	if err := store.WriteStatus(status); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteTranscript(status.ID, testWorkflowKey, []domain.Message{
		{Role: domain.RoleUser, Content: "audit internal/a.go"},
		{Role: domain.RoleAssistant, Content: "reading it", ToolCalls: []domain.ToolCall{
			{ID: "c1", Tool: "read_file", Arguments: json.RawMessage(`{"path":"internal/a.go"}`)},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	output, err := store.Path(status.ID, "items/"+testWorkflowKey+"/output.md")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, []byte("# findings\n\x1b[31mone\x1b[0m\ttwo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir, err := store.Dir(status.ID)
	if err != nil {
		t.Fatal(err)
	}
	return []workflow.Info{{Status: status, Dir: dir, Background: true}}
}

// openWorkflowsLine runs `/workflows` on m and folds every message its Cmd produces.
func openWorkflowsLine(t *testing.T, m Model) Model {
	t.Helper()
	m.input.SetValue("/workflows")
	m, cmd := stepCmd(t, m, keyEnter())
	return foldWorkflowMsgs(t, m, cmd)
}

// foldWorkflowMsgs runs cmd and folds the view's own messages it produced, and any Cmd those folds
// hand back. An item's loading row batches the spinner's first tick beside the item's load
// (busyAfterFold); untickedAll strips it, so the walk never waits out a frame interval.
func foldWorkflowMsgs(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	for _, msg := range untickedAll(t, cmd) {
		switch msg.(type) {
		case workflowsListMsg, workflowItemMsg:
			var next tea.Cmd
			m, next = stepCmd(t, m, msg)
			m = foldWorkflowMsgs(t, m, next)
		}
	}
	return m
}

// workflowsKeyStep presses key on m and folds what the press asked the view to read.
func workflowsKeyStep(t *testing.T, m Model, key tea.KeyPressMsg) Model {
	t.Helper()
	m, cmd := stepCmd(t, m, key)
	return foldWorkflowMsgs(t, m, cmd)
}

// workflowsPaneModel is the fixture's workflow open in the view at the given level, with a screenful
// of transcript behind it: the list, the workflow's detail, or its first item's.
func workflowsPaneModel(t *testing.T, level workflowsLevel) Model {
	t.Helper()
	eng := &fakeEngine{workflowInfos: workflowsFixture(t)}
	m := openWorkflowsLine(t, streamOneScreen(t, newTestModelEng(t, eng, testOpts)))
	if level >= workflowsAtDetail {
		m = workflowsKeyStep(t, m, keyEnter())
	}
	if level >= workflowsAtItem {
		m = workflowsKeyStep(t, m, keyDown()) // off the stage's own row, onto its first item
		m = workflowsKeyStep(t, m, keyEnter())
	}
	if m.workflowsPane.level != level {
		t.Fatalf("precondition: the view is at level %d, want %d", m.workflowsPane.level, level)
	}
	m.layout()
	return m
}

// assertPaneHas fails for every want the painted pane does not carry.
func assertPaneHas(t *testing.T, m Model, wants ...string) {
	t.Helper()
	painted := strip(m.renderWorkflows())
	for _, want := range wants {
		if !strings.Contains(painted, want) {
			t.Errorf("the pane does not carry %q:\n%s", want, painted)
		}
	}
}

// /workflows lists the session's workflows with their state and item counts; ⏎ opens one to its
// stages and items, ⏎ on an item opens its receipt, output and conversation, and esc walks back up
// one level at a time until the pane closes.
func TestWorkflowsViewWalksDownToAnItemAndEscGoesBackUp(t *testing.T) {
	t.Parallel()
	eng := &fakeEngine{workflowInfos: workflowsFixture(t)}
	m := newTestModelEng(t, eng, testOpts)
	m = step(t, m, tea.WindowSizeMsg{Width: 120, Height: 60})

	m = openWorkflowsLine(t, m)
	if !m.workflowsPane.open || m.workflowsPane.level != workflowsAtList {
		t.Fatalf("pane = %+v, want the list open", m.workflowsPane)
	}
	assertPaneHas(t, m, "workflows  (1)", "audit", "· running", "· 1/2 items", "· "+eng.workflowInfos[0].Status.ID)

	m = workflowsKeyStep(t, m, keyEnter())
	if m.workflowsPane.level != workflowsAtDetail {
		t.Fatalf("level = %d after ⏎ on the list, want the detail", m.workflowsPane.level)
	}
	assertPaneHas(t, m, "workflow  audit  (running)", "find", "· fanout · running",
		"#1 internal/a.go", "· ok — found it", "#2 internal/b.go", "flags", "· script · pending")

	m = workflowsKeyStep(t, m, keyEnter()) // on the stage's own row: nothing to open
	if m.workflowsPane.level != workflowsAtDetail {
		t.Fatalf("level = %d after ⏎ on a stage row, want the detail still", m.workflowsPane.level)
	}
	m = workflowsKeyStep(t, m, keyDown())
	m = workflowsKeyStep(t, m, keyEnter())
	if m.workflowsPane.level != workflowsAtItem {
		t.Fatalf("level = %d after ⏎ on an item, want the item", m.workflowsPane.level)
	}
	output := filepath.Join(eng.workflowInfos[0].Dir, "items", testWorkflowKey, "output.md")
	if !slices.Contains(m.workflowsPane.lines, "output: "+output) {
		t.Errorf("the item's rows %q do not name its output file %s", m.workflowsPane.lines, output)
	}
	assertPaneHas(t, m, "find  #1  internal/a.go", "status: ok — found it", "findings: 2", "# findings", "one", "conversation: 2 messages", "user:", "audit internal/a.go",
		`→ read_file {"path":"internal/a.go"}`)
	if painted := m.renderWorkflows(); strings.Contains(painted, "\x1b[31m") {
		t.Errorf("the output file's own escape reached the pane: %q", painted)
	}

	for _, want := range []workflowsLevel{workflowsAtDetail, workflowsAtList} {
		m = workflowsKeyStep(t, m, keyEsc())
		if !m.workflowsPane.open || m.workflowsPane.level != want {
			t.Fatalf("pane = open %v level %d after esc, want level %d", m.workflowsPane.open, m.workflowsPane.level, want)
		}
	}
	m = workflowsKeyStep(t, m, keyEsc())
	if m.workflowsPane.open {
		t.Errorf("the pane is still open after esc on the list")
	}
}

// The item level reads at most workflowOutputReadCap bytes of the item's output file: a file of
// exactly the cap shows whole, one byte more ends on the cut line, and a missing file says so.
func TestWorkflowOutputLinesCutsAtTheReadCap(t *testing.T) {
	t.Parallel()
	cutLine := fmt.Sprintf("  … output cut at %d KiB", workflowOutputReadCap>>10)
	cases := []struct {
		name      string
		size      int // bytes written to output.md; negative removes the file
		isCut     bool
		isMissing bool
	}{
		{name: "exactly the cap", size: workflowOutputReadCap},
		{name: "one byte past the cap", size: workflowOutputReadCap + 1, isCut: true},
		{name: "no output file", size: -1, isMissing: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			info := workflowsFixture(t)[0]
			item := info.Status.Stages[0].Items[0]
			output := filepath.Join(info.Dir, "items", testWorkflowKey, "output.md")
			if tc.size < 0 {
				if err := os.Remove(output); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(output, []byte(strings.Repeat("x", tc.size)), 0o600); err != nil {
				t.Fatal(err)
			}

			lines := workflowOutputLines(info.Dir, info.Status.Stages[0].Name, item, t.TempDir())

			if tc.isMissing {
				if want := []string{"output: " + output + workflowOutputMissing}; !slices.Equal(lines, want) {
					t.Errorf("lines = %q, want %q", lines, want)
				}
				return
			}
			if isCut := slices.Contains(lines, cutLine); isCut != tc.isCut {
				t.Errorf("cut line shown = %v, want %v (last line %q)", isCut, tc.isCut, lines[len(lines)-1])
			}
			if body := strings.TrimPrefix(lines[1], "  "); len(body) != workflowOutputReadCap {
				t.Errorf("body line holds %d bytes, want the cap's %d", len(body), workflowOutputReadCap)
			}
		})
	}
}

// An item still loading paints its loading row with the spinner's frame, the chain turns it while the
// load is out, and the item's rows landing end the wait: the next tick lets the chain die.
func TestWorkflowItemLoadingAnimates(t *testing.T) {
	t.Parallel()
	m := workflowsPaneModel(t, workflowsAtDetail)
	m.opts.UI.Spinner = SpinnerSnake
	m = workflowsKeyStep(t, m, keyDown()) // off the stage's own row, onto its first item

	m, cmd := stepCmd(t, m, keyEnter())
	if !m.workflowsPane.itemLoading() {
		t.Fatalf("precondition: pane = level %d lines %q, want the item loading", m.workflowsPane.level, m.workflowsPane.lines)
	}
	assertLoadingRowTurns(t, m, func(m Model) []string {
		var rows []string
		for _, ln := range popupLines(m.renderWorkflows()) {
			rows = append(rows, popupInterior(ln))
		}
		return rows
	})

	m = foldWorkflowMsgs(t, m, cmd)
	if m.workflowsPane.itemLoading() {
		t.Fatal("the item's load landed and the pane is still loading")
	}
	if painted := strip(m.renderWorkflows()); strings.Contains(painted, popupLoadingRow) {
		t.Errorf("the loading row outlived the item's rows:\n%s", painted)
	}
	if m = step(t, m, spinnerTickMsg{gen: m.spin.gen}); m.spin.isLive {
		t.Error("the chain outlived the wait — a tick after the item landed kept it alive")
	}
}

// esc from an item returns to the row the human opened it from, not to the top of the workflow.
func TestWorkflowsViewEscKeepsTheDetailRow(t *testing.T) {
	t.Parallel()
	m := workflowsPaneModel(t, workflowsAtItem)

	m = workflowsKeyStep(t, m, keyEsc())

	if got := m.workflowsPane.detail.selected; got != 1 {
		t.Errorf("detail highlight = %d after esc, want 1 (the item that was open)", got)
	}
}

// An item whose stage runs no child — a script or ask stage's one line — opens to its receipt and
// says it has no output and no conversation.
func TestWorkflowsViewAScriptItemHasNoChild(t *testing.T) {
	t.Parallel()
	m := workflowsPaneModel(t, workflowsAtDetail)
	m = step(t, m, tea.WindowSizeMsg{Width: 120, Height: 60})
	for range 4 { // the stage row, two items, then the script stage's row and its one line
		m = workflowsKeyStep(t, m, keyDown())
	}

	m = workflowsKeyStep(t, m, keyEnter())

	assertPaneHas(t, m, "status: ok — ran", workflowItemNoChild)
}

// The pane shows an item by its short name — the list row and the item's title — and by its label
// where it records none (a script stage's line), while its output path stays spelled from the label:
// the name is for display, the label is the item's identity.
func TestWorkflowsViewShowsAnItemByItsShortName(t *testing.T) {
	t.Parallel()
	infos := workflowsFixture(t)
	dir := infos[0].Dir
	items := infos[0].Status.Stages[0].Items
	items[0].Label, items[0].Name = dir, "find"
	items[1].Label, items[1].Name = filepath.Join(dir, "part-a"), "part-a"
	const out = "{item}/tools.md"
	setStageOut(t, dir, "find", out)
	eng := &fakeEngine{workflowInfos: infos}
	m := step(t, newTestModelEng(t, eng, testOpts), tea.WindowSizeMsg{Width: 200, Height: 60})
	m = openWorkflowsLine(t, m)

	m = workflowsKeyStep(t, m, keyEnter())

	assertPaneHas(t, m, "#1 find", "#2 part-a", "#1 flags")
	if painted := strip(m.renderWorkflows()); strings.Contains(painted, dir) {
		t.Errorf("the detail carries the workflow folder %s:\n%s", dir, painted)
	}
	for i, tc := range []struct {
		title string
		label string
	}{
		{"find  #1  find", items[0].Label},
		{"find  #2  part-a", items[1].Label},
	} {
		m = workflowsKeyStep(t, m, keyDown())
		m = workflowsKeyStep(t, m, keyEnter())
		assertPaneHas(t, m, tc.title)
		// The `out:` template rendered as the child was handed it: its own "/" stays as written.
		output := strings.ReplaceAll(out, "{item}", tc.label)
		if !slices.ContainsFunc(m.workflowsPane.lines, func(line string) bool {
			return strings.HasPrefix(line, "output: "+output)
		}) {
			t.Errorf("item #%d's rows %q do not name its output %s", i+1, m.workflowsPane.lines, output)
		}
		m = workflowsKeyStep(t, m, keyEsc())
	}
}

// failedStageFixture writes one workflow folder whose status.json is the shape a stage error leaves
// (workflow.Runner): the workflow failed, the stage before the failing one done, the failing stage
// failed, the one after it pending. It returns the listing Engine.Workflows would read of it.
func failedStageFixture(t *testing.T) []workflow.Info {
	t.Helper()
	store, err := workflow.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	plan := workflow.Plan{Name: "audit", Stages: []workflow.Stage{
		{Name: "find", Kind: workflow.StageFanout, Task: "look at {item}"},
		{Name: "report", Kind: workflow.StageMerge, Task: "merge"},
		{Name: "redo", Kind: workflow.StageRepeat, Repeat: "report", When: "sections < 1", Max: 1},
	}}
	status, err := store.Create(plan, "hash", time.Date(2026, 9, 28, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	status.Phase = workflow.PhaseFailed
	status.Stages[0].Phase = workflow.PhaseDone
	status.Stages[1].Phase = workflow.PhaseFailed
	status.Stages[2].Phase = workflow.PhasePending
	if err := store.WriteStatus(status); err != nil {
		t.Fatal(err)
	}
	read, err := store.ReadStatus(status.ID)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := store.Dir(status.ID)
	if err != nil {
		t.Fatal(err)
	}
	return []workflow.Info{{Status: read, Dir: dir}}
}

// A stage whose error failed its workflow reads failed in the detail, never running: the workflow
// is over, and the stages after it stay pending.
func TestWorkflowsViewShowsAFailedStage(t *testing.T) {
	t.Parallel()
	eng := &fakeEngine{workflowInfos: failedStageFixture(t)}
	m := step(t, newTestModelEng(t, eng, testOpts), tea.WindowSizeMsg{Width: 200, Height: 60})
	m = openWorkflowsLine(t, m)

	m = workflowsKeyStep(t, m, keyEnter())

	assertPaneHas(t, m, "· fanout · done", "· merge · failed", "· repeat · pending")
	if painted := strip(m.renderWorkflows()); strings.Contains(painted, "running") {
		t.Errorf("the detail of a failed workflow shows something running:\n%s", painted)
	}
}

// setStageOut rewrites the plan.json of the workflow folder dir so the stage named stage writes its
// items' output to out.
func setStageOut(t *testing.T, dir, stage, out string) {
	t.Helper()
	path := filepath.Join(dir, "plan.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var plan workflow.Plan
	if err := json.Unmarshal(data, &plan); err != nil {
		t.Fatal(err)
	}
	for i := range plan.Stages {
		if plan.Stages[i].Name == stage {
			plan.Stages[i].Out = out
		}
	}
	if data, err = json.Marshal(plan); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// A session with no workflows opens nothing and says so, and a listing that fails is noted with the
// engine's error.
func TestWorkflowsViewEmptyOrFailedListingOpensNothing(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		eng  *fakeEngine
		note string
	}{
		{"empty", &fakeEngine{}, "no workflows in this session"},
		{"error", &fakeEngine{workflowsErr: errors.New("disk gone")}, "could not list workflows: disk gone"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := openWorkflowsLine(t, newTestModelEng(t, tc.eng, testOpts))

			if m.workflowsPane.open {
				t.Errorf("the pane opened: %+v", m.workflowsPane)
			}
			assertLastNote(t, m, tc.note)
		})
	}
}

// /workflows answers while a Turn runs: the pane opens over the running Exchange, takes the keys,
// and its esc closes it without stopping the worker.
func TestWorkflowsViewOpensWhileATurnRuns(t *testing.T) {
	t.Parallel()
	eng := &fakeEngine{workflowInfos: workflowsFixture(t)}
	m := newTestModelEng(t, eng, testOpts)
	m.input.SetValue("open the exchange")
	m, _ = stepCmd(t, m, keyEnter())
	if m.state != stateRunning {
		t.Fatalf("precondition: state = %v, want running", m.state)
	}

	m = openWorkflowsLine(t, m)
	if !m.workflowsPane.open {
		t.Fatal("the pane did not open while the Turn runs")
	}
	m = workflowsKeyStep(t, m, keyEnter())
	if m.workflowsPane.level != workflowsAtDetail {
		t.Errorf("⏎ did not reach the pane mid-Turn: level = %d", m.workflowsPane.level)
	}
	m = workflowsKeyStep(t, m, keyEsc())
	m = workflowsKeyStep(t, m, keyEsc())

	if m.workflowsPane.open || m.state != stateRunning {
		t.Errorf("after esc×2: pane open %v, state %v; want closed and still running", m.workflowsPane.open, m.state)
	}
}

// A workflow phase re-reads the listing while the pane is up — keeping the level it is at — and reads
// nothing while it is closed.
func TestWorkflowsViewRefreshesOnAWorkflowPhase(t *testing.T) {
	t.Parallel()
	m := workflowsPaneModel(t, workflowsAtDetail)
	eng := m.eng.(*fakeEngine)
	infos := workflowsFixture(t)
	infos[0].Status.Stages[0].Items[1].Phase = workflow.PhaseDone
	infos[0].Status.Stages[0].Items[1].Receipt = &workflow.Receipt{Status: workflow.StatusPartial, Summary: "half"}
	eng.mu.Lock()
	eng.workflowInfos, eng.workflowListings = infos, 0
	eng.mu.Unlock()
	phase := eventMsg{Event: domain.WorkflowPhaseEvent{Phase: domain.WorkflowItemFinished, Workflow: "w", Background: true}}

	m, cmd := stepCmd(t, m, phase)
	m = foldWorkflowMsgs(t, m, cmd)

	if m.workflowsPane.level != workflowsAtDetail {
		t.Errorf("level = %d after the refresh, want the detail kept", m.workflowsPane.level)
	}
	assertPaneHas(t, m, "· partial — half")

	m = workflowsKeyStep(t, m, keyEsc())
	m = workflowsKeyStep(t, m, keyEsc())
	eng.mu.Lock()
	eng.workflowListings = 0
	eng.mu.Unlock()
	_, cmd = stepCmd(t, m, phase)
	cmdMsgs(cmd)
	if eng.workflowListings != 0 {
		t.Errorf("a phase with the pane closed read the listing %d times, want none", eng.workflowListings)
	}
}

// A listing a newer read has overtaken folds nothing: the older read lands last and would otherwise
// put back what the newer one replaced.
func TestWorkflowsViewDropsAnOvertakenListing(t *testing.T) {
	t.Parallel()
	m := workflowsPaneModel(t, workflowsAtList)
	stale := m.listWorkflows(false)
	fresh := m.listWorkflows(false)
	staleMsg := stale().(workflowsListMsg)
	staleMsg.infos = nil

	m = step(t, m, fresh())
	m = step(t, m, staleMsg)

	if len(m.workflowsPane.infos) != 1 {
		t.Errorf("listing = %d workflows after the overtaken read landed, want the newer read's 1", len(m.workflowsPane.infos))
	}
}

// The pointer answers the view as the browser's rule does: a click on an item seats the highlight, a
// second click on it is the ⏎ that opens it, and a click outside the pane closes it.
func TestWorkflowsViewClickOpensAnItemAndAClickOutsideCloses(t *testing.T) {
	t.Parallel()
	m := workflowsPaneModel(t, workflowsAtDetail)
	x, y := frameCell(t, m, "#2 internal/b.go")

	m = step(t, m, leftClick(x, y))
	if m.workflowsPane.detail.selected != 2 || m.workflowsPane.level != workflowsAtDetail {
		t.Fatalf("after one click: highlight %d at level %d, want row 2 seated at the detail",
			m.workflowsPane.detail.selected, m.workflowsPane.level)
	}
	m, cmd := stepCmd(t, m, leftClick(x, y))
	m = foldWorkflowMsgs(t, m, cmd)
	if m.workflowsPane.level != workflowsAtItem || m.workflowsPane.ref.item != 1 {
		t.Fatalf("after the second click: level %d on item %d, want the second item open", m.workflowsPane.level, m.workflowsPane.ref.item)
	}

	m = step(t, m, leftClick(0, 0))

	if m.workflowsPane.open {
		t.Error("a click outside the pane left it open")
	}
}

// workflowsVerbStep presses key on m and folds every message its Cmd produced — a stop's answer, a
// re-run's launch answer — and what those folds hand back.
func workflowsVerbStep(t *testing.T, m Model, key tea.KeyPressMsg) Model {
	t.Helper()
	m, cmd := stepCmd(t, m, key)
	for _, msg := range cmdMsgs(cmd) {
		m, _ = stepCmd(t, m, msg)
	}
	return m
}

// In a workflow's detail ^x stops the workflow it shows, and the pane stays where it was; a stop the
// engine refuses is noted in its own words.
func TestWorkflowsViewCtrlXStopsTheShownWorkflow(t *testing.T) {
	t.Parallel()
	m := workflowsPaneModel(t, workflowsAtDetail)
	eng := m.eng.(*fakeEngine)
	id := m.workflowsPane.shown

	m = workflowsVerbStep(t, m, keyCtrl('x'))

	if stops, reruns := eng.workflowActions(); !slices.Equal(stops, []string{id}) || len(reruns) != 0 {
		t.Errorf("stops = %v, reruns = %v; want one stop of %s and no re-run", stops, reruns, id)
	}
	if !m.workflowsPane.open || m.workflowsPane.level != workflowsAtDetail {
		t.Errorf("after ^x: pane open %v at level %d, want the detail kept", m.workflowsPane.open, m.workflowsPane.level)
	}

	eng.mu.Lock()
	eng.stopWorkflowFn = func(string) error { return errors.New("apogee: no background workflow is running") }
	eng.mu.Unlock()
	m = workflowsVerbStep(t, m, keyCtrl('x'))
	if note := lastNote(m); note != "apogee: no background workflow is running" {
		t.Errorf("a refused stop noted %q, want the engine's refusal", note)
	}
}

// In a workflow's detail ^r re-runs its failed items: the launch goes off the loop under the /bg
// latch and folds as a /bg launch does — at idle, and at once while a Turn runs.
func TestWorkflowsViewCtrlRRerunsTheFailedItems(t *testing.T) {
	t.Parallel()
	if workflowRerunKey != "ctrl+r" || workflowStopKey != "ctrl+x" {
		t.Fatalf("the detail's chords are %q and %q, want ctrl+r and ctrl+x", workflowRerunKey, workflowStopKey)
	}
	m := workflowsPaneModel(t, workflowsAtDetail)
	eng := m.eng.(*fakeEngine)
	id := m.workflowsPane.shown

	pressed, cmd := stepCmd(t, m, keyCtrl('r'))
	if !pressed.holds.has(holdBgLaunch) {
		t.Error("^r did not latch the launch while the re-run reads the engine")
	}
	for _, msg := range cmdMsgs(cmd) {
		pressed, _ = stepCmd(t, pressed, msg)
	}
	if stops, reruns := eng.workflowActions(); !slices.Equal(reruns, []string{id}) || len(stops) != 0 {
		t.Errorf("reruns = %v, stops = %v; want one re-run of %s and no stop", reruns, stops, id)
	}
	if pressed.holds.has(holdBgLaunch) {
		t.Error("the re-run's answer did not release the launch latch")
	}
	if note, want := lastNote(pressed), "started "+id+" in the background"; note != want {
		t.Errorf("the re-run noted %q, want %q", note, want)
	}

	busy := m
	busy.state = stateRunning
	busy, cmd = stepCmd(t, busy, keyCtrl('r'))
	if !busy.holds.has(holdBgLaunch) {
		t.Error("a ^r mid-Turn did not latch the launch")
	}
	for _, msg := range cmdMsgs(cmd) {
		busy, _ = stepCmd(t, busy, msg)
	}
	if _, reruns := eng.workflowActions(); !slices.Equal(reruns, []string{id, id}) {
		t.Errorf("reruns = %v, want a second re-run of %s started mid-Turn", reruns, id)
	}
	if busy.holds.has(holdBgLaunch) || busy.state != stateRunning {
		t.Errorf("latched %v in state %v; want the latch released and the Turn still running",
			busy.holds.has(holdBgLaunch), busy.state)
	}
}

// ^r is a chord with no queue to wait in, so while another launch or a git action holds, or a
// command is queued ahead of it, it is refused with workflowRerunNotIdle and the engine is not
// reached — mid-Turn or not.
func TestWorkflowsViewCtrlRRerunRefusedBehindALaunchAGitActionOrAQueuedCommand(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		setup func(*Model)
	}{
		{"a /bg launch in flight", func(m *Model) { m.holds.hold(holdBgLaunch) }},
		{"a git action running", func(m *Model) { m.holds.hold(holdGitAction) }},
		{"a command queued mid-Turn", func(m *Model) {
			m.state = stateRunning
			m.deferredCommands = []parsedInput{parseInput("/clear", nil)}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m := workflowsPaneModel(t, workflowsAtDetail)
			eng := m.eng.(*fakeEngine)
			c.setup(&m)
			latched := m.holds.has(holdBgLaunch)

			m = workflowsVerbStep(t, m, keyCtrl('r'))

			if _, reruns := eng.workflowActions(); len(reruns) != 0 {
				t.Errorf("a refused ^r reached the engine: reruns = %v", reruns)
			}
			if m.holds.has(holdBgLaunch) != latched {
				t.Errorf("a refused ^r changed the launch latch to %v", m.holds.has(holdBgLaunch))
			}
			if note := lastNote(m); note != workflowRerunNotIdle {
				t.Errorf("a refused ^r noted %q, want %q", note, workflowRerunNotIdle)
			}
		})
	}
}

// While an actuation is in flight ^r is refused through the predicate that refuses /bg, with the
// latch's own note: the launch latch stays unset and the engine is not reached.
func TestWorkflowsViewCtrlRRerunRefusedWhileAnActuationIsInFlight(t *testing.T) {
	t.Parallel()
	m := workflowsPaneModel(t, workflowsAtDetail)
	eng := m.eng.(*fakeEngine)
	m.actuation.inFlight, m.actuation.verb, m.actuation.profile = true, verbLoad, "big"

	// The Cmd may carry the spinner's tick — the in-flight actuation is an idle wait the status line
	// spins for (busy.go) — and nothing else.
	pressed, cmd := stepCmd(t, m, keyCtrl('r'))
	if msgs := untickedAll(t, cmd); len(msgs) != 0 {
		t.Errorf("^r during an actuation returned a launch Cmd: %v", msgs)
	}
	if pressed.holds.has(holdBgLaunch) {
		t.Error("^r during an actuation latched the /bg launch")
	}
	if _, reruns := eng.workflowActions(); len(reruns) != 0 {
		t.Errorf("^r during an actuation reached the engine: reruns = %v", reruns)
	}
	if note, want := lastNote(pressed), m.actuationBlockNote(); note != want {
		t.Errorf("^r during an actuation noted %q, want %q", note, want)
	}
}

// The verbs are chords, never letters, and only a workflow's detail answers them: a bare r or x does
// nothing there, and ^x and ^r on the list or an item's reading reach no engine call.
func TestWorkflowsViewVerbsAreDetailChordsOnly(t *testing.T) {
	t.Parallel()
	for _, level := range []workflowsLevel{workflowsAtList, workflowsAtDetail, workflowsAtItem} {
		m := workflowsPaneModel(t, level)
		eng := m.eng.(*fakeEngine)
		keys := []tea.KeyPressMsg{keyRune('r'), keyRune('x')}
		if level != workflowsAtDetail {
			keys = append(keys, keyCtrl('x'), keyCtrl('r'))
		}
		for _, key := range keys {
			m = workflowsVerbStep(t, m, key)
		}
		if stops, reruns := eng.workflowActions(); len(stops) != 0 || len(reruns) != 0 {
			t.Errorf("level %d: stops = %v, reruns = %v; want no engine call", level, stops, reruns)
		}
		if !m.workflowsPane.open || m.workflowsPane.level != level || m.holds.has(holdBgLaunch) {
			t.Errorf("level %d: pane open %v at level %d, latch %v; want it untouched", level, m.workflowsPane.open, m.workflowsPane.level, m.holds.has(holdBgLaunch))
		}
	}
}

// ----------------------------------------------------------------------------
// ^s — saving a fan_out's workflow as a recipe skill
// ----------------------------------------------------------------------------

// savePaneModel is one workflow of plan, run for recipe ("" for a fan_out's), open in the view's
// detail, with an apogee home to save into and a catalog that already serves the skill `audit`. It
// returns the home and the count of skill re-scans the save fires.
func savePaneModel(t *testing.T, plan workflow.Plan, recipe string) (Model, string, *int) {
	t.Helper()
	store, err := workflow.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	status, err := store.Create(plan, "hash", time.Date(2026, 9, 28, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	status.Recipe = recipe
	dir, err := store.Dir(status.ID)
	if err != nil {
		t.Fatal(err)
	}
	opts, reloads := reloadOpts()
	opts.ConfigHome = t.TempDir()
	current := []skills.Skill{{ID: "audit", DisplayName: "Audit", Summary: "audit", Body: "AUDIT"}}
	opts.Skills = reloadableCatalog{skills: &current}
	eng := &fakeEngine{workflowInfos: []workflow.Info{{Status: status, Dir: dir}}}
	m := openWorkflowsLine(t, newTestModelEng(t, eng, opts))
	m = workflowsKeyStep(t, m, keyEnter())
	if m.workflowsPane.level != workflowsAtDetail {
		t.Fatalf("precondition: the view is at level %d, want the detail", m.workflowsPane.level)
	}
	m.layout()
	return m, opts.ConfigHome, reloads
}

// saveFanOutPlan is a plan of a fan_out's shape, its items a files glob.
func saveFanOutPlan() workflow.Plan {
	return workflow.Plan{Name: "scan the handlers", Stages: []workflow.Stage{
		{Name: "fanout", Kind: workflow.StageFanout, Task: "scan {item}", Over: &workflow.ItemSource{Files: "internal/**/*.go"}},
		{Name: "merge", Kind: workflow.StageMerge, Task: "merge the findings"},
	}}
}

// typeName types name into the open name row a key at a time and presses ⏎, running the save the
// press starts and every Cmd its fold hands back.
func typeName(t *testing.T, m Model, name string) Model {
	t.Helper()
	for _, r := range name {
		m = step(t, m, keyRune(r))
	}
	m, cmd := stepCmd(t, m, keyEnter())
	for cmd != nil {
		var next tea.Cmd
		for _, msg := range cmdMsgs(cmd) {
			var more tea.Cmd
			m, more = stepCmd(t, m, msg)
			next = tea.Batch(next, more)
		}
		cmd = next
	}
	return m
}

// errorTexts is every error entry of m's transcript, in order.
func errorTexts(m Model) []string {
	var out []string
	for _, e := range m.transcript.entries {
		if e.kind == entryError {
			out = append(out, e.text)
		}
	}
	return out
}

// ^s in a fan_out's detail opens the name row; the name typed into it — a bare s included — is
// the skill the workflow is saved as: <home>/skills/<name>/SKILL.md, a recipe of the workflow's
// stages with its files glob as the scope input, loadable at once through the re-scan the save fires.
func TestWorkflowsViewCtrlSSavesAFanOutAsARecipe(t *testing.T) {
	t.Parallel()
	if workflowSaveKey != "ctrl+s" {
		t.Fatalf("the save chord is %q, want ctrl+s", workflowSaveKey)
	}
	plan := saveFanOutPlan()
	m, home, reloads := savePaneModel(t, plan, "")

	m = step(t, m, keyCtrlS())
	if !m.workflowsPane.naming {
		t.Fatal("^s did not open the name row")
	}
	m = step(t, m, keyRune('s'))
	assertPaneHas(t, m, workflowSavePrompt+"s", workflowsNamingHint)
	m = step(t, m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	m = typeName(t, m, "scan-handlers")

	if m.workflowsPane.naming || !m.workflowsPane.open || m.workflowsPane.level != workflowsAtDetail {
		t.Errorf("after the save: naming %v, open %v, level %d; want the detail back", m.workflowsPane.naming, m.workflowsPane.open, m.workflowsPane.level)
	}
	dir := filepath.Join(home, "skills", "scan-handlers")
	if note, want := lastNote(m), `recipe "scan-handlers" written to `+dir+" — /scan-handlers runs it"; note != want {
		t.Errorf("the save noted %q, want %q (errors: %v)", note, want, errorTexts(m))
	}
	if *reloads != 1 {
		t.Errorf("the save fired %d skill re-scans, want 1", *reloads)
	}
	catalog, _ := skills.Load(skills.Sources{Home: home})
	skill, ok := catalog.Get("scan-handlers")
	if !ok || skill.Recipe == nil {
		t.Fatal("the saved skill does not load as a recipe")
	}
	if got := skill.Recipe.Stages; len(got) != 2 || got[0].Over == nil || got[0].Over.Files != "{scope}" ||
		got[0].Task != plan.Stages[0].Task || got[1].Task != plan.Stages[1].Task {
		t.Errorf("the saved recipe runs %+v; want the plan's stages over {scope}", got)
	}
	if len(skill.Inputs) != 1 || skill.Inputs[0].Default != "internal/**/*.go" {
		t.Errorf("the saved recipe declares %+v; want scope defaulting to the glob", skill.Inputs)
	}
}

// A paste over the /workflows view is claimed: at the list, which has no field to type into, it is
// dropped, and it never reaches the prompt draft standing behind the pane (layout.md: nothing is
// typed or pasted into the prompt box while a pop-up is up).
func TestWorkflowsViewPasteNeverReachesTheDraft(t *testing.T) {
	t.Parallel()
	m := workflowsPaneModel(t, workflowsAtList)
	m.input.SetValue("keep")

	m, cmd := stepCmd(t, m, tea.PasteMsg{Content: "pasted\ntext"})

	if cmd != nil {
		t.Errorf("a paste over the list dispatched a Cmd; it must be dropped")
	}
	if got := m.input.Value(); got != "keep" {
		t.Errorf("prompt draft = %q, want it untouched by a paste over /workflows", got)
	}
	if !m.workflowsPane.open || m.workflowsPane.level != workflowsAtList {
		t.Errorf("after the paste: open %v, level %d; want the list still up", m.workflowsPane.open, m.workflowsPane.level)
	}
}

// While the ^s name row is open a paste is typing into it, folded onto its one line as the
// /sessions rename folds one, and the prompt draft behind the pane keeps its text.
func TestWorkflowsViewPasteLandsInTheNameRow(t *testing.T) {
	t.Parallel()
	m, _, _ := savePaneModel(t, saveFanOutPlan(), "")
	m.input.SetValue("keep")
	m = step(t, m, keyCtrlS())
	if !m.workflowsPane.naming {
		t.Fatal("precondition: ^s did not open the name row")
	}

	m = step(t, m, tea.PasteMsg{Content: "scan\nhandlers"})

	if got, want := m.workflowsPane.nameBuf.value(), "scan handlers"; got != want {
		t.Errorf("name buffer = %q, want %q", got, want)
	}
	if got := m.input.Value(); got != "keep" {
		t.Errorf("prompt draft = %q, want it untouched by a paste into the name row", got)
	}
}

// The ^s name row is a modal surface within the modal, as the browser's rename is: while it is open
// every click — outside the box or over it — is claimed and ignored, so the pane stays up, the row
// stays open and the name typed so far is kept.
func TestWorkflowsViewClickIsSwallowedByTheNameRow(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		at   func(paneTop int) (x, y int)
	}{
		{"outside the box", func(int) (int, int) { return 0, 0 }},
		{"over the pane", func(paneTop int) (int, int) { return 2, paneTop + 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base, paneTop := namingRowModel(t)
			x, y := tc.at(paneTop)

			after, cmd := stepCmd(t, base, leftClick(x, y))

			if cmd != nil {
				t.Errorf("the swallowed click dispatched a Cmd")
			}
			if !after.workflowsPane.open {
				t.Fatal("the click closed /workflows out from under the name being typed")
			}
			if !after.workflowsPane.naming {
				t.Error("the click cancelled the name row")
			}
			if got, want := after.workflowsPane.nameBuf.value(), "sca"; got != want {
				t.Errorf("name buffer = %q, want %q kept", got, want)
			}
			if after.transcriptSel.active {
				t.Error("the swallowed click armed a transcript selection; the modal owns it")
			}
			if after.clickArmed.ok {
				t.Errorf("the swallowed click armed a row: %+v", after.clickArmed)
			}
		})
	}
}

// namingRowModel is a /workflows detail view with the ^s name row open and "sca" typed into it,
// plus the frame row the pane's top sits on. Each parallel subtest builds its own: the Model's
// memos are pointer-held and written on render, so a Model shared across goroutines races (doc.go).
func namingRowModel(t *testing.T) (Model, int) {
	t.Helper()
	m, _, _ := savePaneModel(t, saveFanOutPlan(), "")
	m = step(t, m, keyCtrlS())
	for _, r := range "sca" {
		m = step(t, m, keyRune(r))
	}
	if !m.workflowsPane.naming {
		t.Fatal("precondition: ^s did not open the name row")
	}
	paneTop, _, ok := m.frameSpans().pane(paneWorkflows)
	if !ok {
		t.Fatal("precondition: the /workflows pane is not on the frame")
	}
	return m, paneTop
}

// The name row's buffer sits behind a copyOnWriteField: a Model snapshot taken AFTER the first
// keystroke into it — once the two copies point at one field — keeps its name while the other copy
// types a second key.
func TestWorkflowsNameCopyKeepsItsOwnText(t *testing.T) {
	t.Parallel()
	m, _, _ := savePaneModel(t, saveFanOutPlan(), "")
	m = step(t, step(t, m, keyCtrlS()), keyRune('a'))
	snapshot := m

	typed := step(t, m, keyRune('b'))

	if got := typed.workflowsPane.nameBuf.value(); got != "ab" {
		t.Errorf("typed copy's name = %q, want %q", got, "ab")
	}
	if got := snapshot.workflowsPane.nameBuf.value(); got != "a" {
		t.Errorf("snapshot's name = %q, want %q: typing on the other copy reached it", got, "a")
	}
}

// A bare s in the detail is no verb: it opens no name row and writes nothing. esc closes an open
// name row and saves nothing.
func TestWorkflowsViewBareSOrEscSavesNothing(t *testing.T) {
	t.Parallel()
	m, home, _ := savePaneModel(t, saveFanOutPlan(), "")

	m = step(t, m, keyRune('s'))
	if m.workflowsPane.naming {
		t.Error("a bare s opened the name row; the verb is the ^s chord")
	}
	m = step(t, m, keyCtrlS())
	for _, r := range "kept" {
		m = step(t, m, keyRune(r))
	}
	m = step(t, m, keyEsc())
	if m.workflowsPane.naming || m.workflowsPane.level != workflowsAtDetail {
		t.Errorf("esc: naming %v at level %d; want the name row closed on the detail", m.workflowsPane.naming, m.workflowsPane.level)
	}
	if _, err := os.Stat(filepath.Join(home, "skills")); !os.IsNotExist(err) {
		t.Errorf("nothing was saved, yet the library exists: %v", err)
	}
}

// A name that is a path or carries a space, one a skill or a command already answers to, and one a
// folder in the library already holds are each refused with an error entry, and nothing is
// overwritten.
func TestWorkflowsViewSaveRefusesATakenOrMalformedName(t *testing.T) {
	t.Parallel()
	m, home, _ := savePaneModel(t, saveFanOutPlan(), "")
	existing := filepath.Join(home, "skills", "mine", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(existing), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(existing, []byte("edited"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ name, want string }{
		{"../x", "not a skill name"},
		{"two words", "not a skill name"},
		{"audit", `a skill is already named "audit"`},
		{"workflows", `a command is already named "workflows"`},
		{"mine", "already exists"},
	} {
		m = step(t, m, keyCtrlS())
		m = typeName(t, m, tc.name)
		errs := errorTexts(m)
		if len(errs) == 0 || !strings.Contains(errs[len(errs)-1], tc.want) {
			t.Errorf("saving as %q: errors %v, want the last to say %q", tc.name, errs, tc.want)
		}
	}
	if data, _ := os.ReadFile(existing); string(data) != "edited" {
		t.Errorf("the existing skill now holds %q; it was overwritten", data)
	}
	if _, err := os.Stat(filepath.Join(home, "x")); !os.IsNotExist(err) {
		t.Errorf("../x reached outside the library: %v", err)
	}
	for _, name := range []string{"audit", "workflows", "two words"} {
		if _, err := os.Stat(filepath.Join(home, "skills", name)); !os.IsNotExist(err) {
			t.Errorf("a refused %q left a folder: %v", name, err)
		}
	}
}

// A recipe's workflow is already a recipe: ^s says which and opens no name row.
func TestWorkflowsViewSaveRefusesARecipesWorkflow(t *testing.T) {
	t.Parallel()
	m, _, _ := savePaneModel(t, saveFanOutPlan(), "audit")

	m = step(t, m, keyCtrlS())
	if m.workflowsPane.naming {
		t.Error("^s opened the name row on a recipe's workflow")
	}
	if note, want := lastNote(m), fmt.Sprintf(workflowSaveRecipe, "audit"); note != want {
		t.Errorf("^s noted %q, want %q", note, want)
	}
}

// ----------------------------------------------------------------------------
// ^a — answering a waiting prompt from a workflow's detail
// ----------------------------------------------------------------------------

// waitingWorkflowsModel is the fixture's workflow running in the background with prompt waiting on
// the human, and /workflows open on its list: the waiting phase folded while the pane was up, so the
// idle offer held it. The prompt is re-aimed at the fixture's workflow.
func waitingWorkflowsModel(t *testing.T, prompt domain.WorkflowPrompt) (Model, *fakeEngine) {
	t.Helper()
	infos := workflowsFixture(t)
	id := infos[0].Status.ID
	prompt.Workflow = id
	eng := &fakeEngine{workflowInfos: infos, workflowPrompts: []domain.WorkflowPrompt{prompt}}
	m := openWorkflowsLine(t, streamOneScreen(t, newTestModelEng(t, eng, testOpts)))
	started := domain.WorkflowPhaseEvent{Phase: domain.WorkflowStarted, Workflow: id, Name: bgWorkflowName, Background: true}
	waiting := started
	waiting.Phase = domain.WorkflowWaiting
	m = foldEvents(t, m, started, waiting)
	if !m.workflowsPane.open || m.state != stateIdle || m.pendingAsk != nil || m.pending != nil {
		t.Fatalf("precondition: pane open %v, state %v; want the list up and the prompt held", m.workflowsPane.open, m.state)
	}
	m.layout()
	return m, eng
}

// answerFromDetail opens the listed workflow's detail and presses ^a there.
func answerFromDetail(t *testing.T, m Model) Model {
	t.Helper()
	m = workflowsKeyStep(t, m, keyEnter())
	if m.workflowsPane.level != workflowsAtDetail {
		t.Fatalf("precondition: the view is at level %d, want the detail", m.workflowsPane.level)
	}
	return step(t, m, keyCtrl('a'))
}

// A workflow a prompt of it waits on reads `waiting for you` on its row and offers ^a in its detail;
// ^a closes the pane and opens the prompt in the pane its kind takes — a question under its
// workflow's line — and the answer reaches the engine and leaves the TUI idle, no worker resumed.
func TestWorkflowsViewCtrlAOpensTheWaitingPromptAndTheAnswerReturnsToIdle(t *testing.T) {
	t.Parallel()
	if workflowAnswerKey != "ctrl+a" {
		t.Fatalf("the answer chord is %q, want ctrl+a", workflowAnswerKey)
	}
	cases := []struct {
		name   string
		prompt domain.WorkflowPrompt
		answer tea.KeyPressMsg
		want   workflowPromptAnswer
	}{
		{"question", bgQuestion(7), keyEnter(), workflowPromptAnswer{id: 7, answer: domain.WorkflowPromptAnswer{Text: "yes"}}},
		{"approval", bgApproval(3), keyRune('a'), workflowPromptAnswer{id: 3, answer: domain.WorkflowPromptAnswer{Decision: domain.ApprovalAllow}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m, eng := waitingWorkflowsModel(t, tc.prompt)
			assertPaneHas(t, m, "waiting for you")
			detail := workflowsKeyStep(t, m, keyEnter())
			assertPaneHas(t, detail, "^a answer")

			m = answerFromDetail(t, m)

			if m.workflowsPane.open {
				t.Error("^a left the /workflows pane open")
			}
			switch tc.prompt.Question {
			case nil:
				if m.state != stateAwaitingApproval || m.pending == nil || m.pending.Workflow == nil || m.pending.Workflow.ID != tc.want.id {
					t.Fatalf("state %v, pane %+v; want the approval open", m.state, m.pending)
				}
			default:
				if m.state != stateAwaitingAsk || m.pendingAsk == nil || m.pendingAsk.Workflow == nil || m.pendingAsk.Workflow.ID != tc.want.id {
					t.Fatalf("state %v, pane %+v; want the question open", m.state, m.pendingAsk)
				}
				if q := m.pendingAsk.Request.Question; !strings.HasPrefix(q, "background workflow sweep asks:\n") {
					t.Errorf("question = %q, want it led by the workflow's line", q)
				}
			}
			m = step(t, armed(m), tc.answer)
			if got := eng.answers(); len(got) != 1 || got[0] != tc.want {
				t.Errorf("answers = %+v, want [%+v]", got, tc.want)
			}
			if m.state != stateIdle || m.pending != nil || m.pendingAsk != nil || m.worker.cancel != nil {
				t.Errorf("state %v, worker %v; want idle with no worker", m.state, m.worker.cancel != nil)
			}
		})
	}
}

// A prompt esc sent back to the queue opens again through ^a before any Exchange ends, its
// dismissal cleared.
func TestWorkflowsViewCtrlAReopensADismissedPrompt(t *testing.T) {
	t.Parallel()
	m, _ := waitingWorkflowsModel(t, bgQuestion(7))
	m = answerFromDetail(t, m)
	m = step(t, m, keyEsc())
	if m.state != stateIdle || m.pendingAsk != nil || !m.workflows.dismissed[7] {
		t.Fatalf("state %v, dismissed %v; want the question sent back to the queue", m.state, m.workflows.dismissed)
	}

	m = answerFromDetail(t, openWorkflowsLine(t, m))

	if m.state != stateAwaitingAsk || m.pendingAsk == nil || m.pendingAsk.Workflow.ID != 7 {
		t.Fatalf("state %v; want the dismissed question open again", m.state)
	}
	if m.workflows.dismissed[7] {
		t.Error("the reopened question is still marked dismissed")
	}
}

// ^a while the session is not idle — mid-Turn, or on an error not yet dismissed — opens nothing,
// reads no queue and says why; the pane stays on the detail. At errored the pane takes no keys at
// all (its keyOpen is the live states), so ^a pressed there reaches no verb and opens nothing; the
// verb's own gate refuses errored with the same note all the same.
func TestWorkflowsViewCtrlANotIdleNotes(t *testing.T) {
	t.Parallel()
	for _, state := range []uiState{stateRunning, stateErrored} {
		m, eng := waitingWorkflowsModel(t, bgQuestion(7))
		m = workflowsKeyStep(t, m, keyEnter())
		m.state = state
		listings := eng.listings()

		pressed := step(t, m, keyCtrl('a'))
		gated, _ := m.workflowsVerb(keyCtrl('a'))

		if note := lastNote(gated.(Model)); note != workflowAnswerNotIdle {
			t.Errorf("state %v: the verb noted %q, want %q", state, note, workflowAnswerNotIdle)
		}
		if note := lastNote(pressed); state == stateRunning && note != workflowAnswerNotIdle {
			t.Errorf("state %v: ^a noted %q, want %q", state, note, workflowAnswerNotIdle)
		}
		for _, got := range []Model{pressed, gated.(Model)} {
			if got.pendingAsk != nil || got.state != state || !got.workflowsPane.open || got.workflowsPane.level != workflowsAtDetail {
				t.Errorf("state %v: pane %v, now %v, view open %v; want nothing opened", state, got.pendingAsk != nil, got.state, got.workflowsPane.open)
			}
		}
		if eng.listings() != listings {
			t.Errorf("state %v: ^a read the engine's queue (%d→%d listings)", state, listings, eng.listings())
		}
	}
}

// ^a on a workflow with nothing waiting does nothing: no note, no pane, the detail kept, and no ^a
// on its hint.
func TestWorkflowsViewCtrlAWithNothingWaitingDoesNothing(t *testing.T) {
	t.Parallel()
	m := workflowsPaneModel(t, workflowsAtDetail)
	notes := len(noteTexts(m))
	if strings.Contains(strip(m.renderWorkflows()), "^a answer") {
		t.Error("the detail offers ^a with nothing waiting")
	}

	m = step(t, m, keyCtrl('a'))

	if len(noteTexts(m)) != notes || m.state != stateIdle || !m.workflowsPane.open || m.workflowsPane.level != workflowsAtDetail {
		t.Errorf("state %v, pane open %v at level %d; want ^a to do nothing", m.state, m.workflowsPane.open, m.workflowsPane.level)
	}
}

// A list row counts the items the engine's tally counts: a fan-out stage's, done when it holds a
// receipt — never a verify stage's item, and never a skipped fan-out's.
func TestWorkflowsListRowCountsFanOutItemsOnly(t *testing.T) {
	t.Parallel()
	done := func(status workflow.Status) workflow.ItemStatus {
		return workflow.ItemStatus{Phase: workflow.PhaseDone, Receipt: &workflow.Receipt{Status: status}}
	}
	info := workflow.Info{Status: workflow.RunStatus{ID: "wf-1", Name: "audit", Phase: workflow.PhaseDone, Stages: []workflow.StageStatus{
		{Name: "find", Kind: workflow.StageFanout, Phase: workflow.PhaseDone, Items: []workflow.ItemStatus{
			done(workflow.StatusOK), done(workflow.StatusBlocked), {Phase: workflow.PhaseStopped},
		}},
		{Name: "check", Kind: workflow.StageVerify, Phase: workflow.PhaseDone, Items: []workflow.ItemStatus{
			done(workflow.StatusOK), done(workflow.StatusOK),
		}},
		{Name: "again", Kind: workflow.StageFanout, Phase: workflow.PhaseSkipped, Items: []workflow.ItemStatus{
			{Phase: workflow.PhasePending},
		}},
	}}}
	row := workflowListRow(info, false)
	if got, want := row[2], "· 2/3 items"; got != want {
		t.Errorf("item count cell = %q, want %q (row %q)", got, want, row)
	}
}

// A workflow's state is the engine's StateOf, the TUI adding only `waiting for you` for a background
// run whose prompt waits on the human; a recorded phase reads with its escapes stripped.
func TestWorkflowsStateMapsTheEngineState(t *testing.T) {
	t.Parallel()
	recorded := func(phase workflow.Phase) workflow.Info {
		return workflow.Info{Status: workflow.RunStatus{Phase: phase}}
	}
	for _, tc := range []struct {
		name    string
		info    workflow.Info
		waiting bool
		want    string
	}{
		{"queued", workflow.Info{Queued: true, Background: true}, true, workflowStateQueued},
		{"waiting", workflow.Info{Background: true}, true, workflowStateWaiting},
		{"running", workflow.Info{Background: true}, false, workflowStateRunning},
		{"recorded running", recorded(workflow.PhaseRunning), true, "running"},
		{"escape in the phase", recorded(workflow.Phase("do\x1b[31mne")), false, "done"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := workflowState(tc.info, tc.waiting); got != tc.want {
				t.Errorf("state = %q, want %q", got, tc.want)
			}
		})
	}
}

// An item's status in the /workflows view takes its status word from the engine: its phase until
// its receipt is in, then the receipt's status and its summary.
func TestWorkflowItemStatus_ReadsTheEngineStatusWord(t *testing.T) {
	t.Parallel()
	done := func(summary string) workflow.ItemStatus {
		return workflow.ItemStatus{Phase: workflow.PhaseDone, Receipt: &workflow.Receipt{Status: workflow.StatusPartial, Summary: summary}}
	}
	for _, tc := range []struct {
		name string
		item workflow.ItemStatus
		want string
	}{
		{"pending", workflow.ItemStatus{Phase: workflow.PhasePending}, "pending"},
		{"running", workflow.ItemStatus{Phase: workflow.PhaseRunning}, "running"},
		{"done with a summary", done("half of it"), "partial — half of it"},
		{"done without a summary", done(""), "partial"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := workflowItemStatus(tc.item); got != tc.want {
				t.Errorf("workflowItemStatus = %q, want %q", got, tc.want)
			}
		})
	}
}

// ----------------------------------------------------------------------------
// A background sub_agent's workflow (ADR 0094 D9)
// ----------------------------------------------------------------------------

// The words the background sub_agent fixture's one item ended on.
const (
	subAgentWorkflowName   = "scout"
	subAgentWorkflowReport = "The scout found three files."
)

// subAgentWorkflowsFixture writes the one-item workflow a background sub_agent call runs as — its
// stage carrying the call's arguments, so the store records its `sub_agent` origin — ended ok on
// the receipt the engine builds from the child's report, which its output file holds.
func subAgentWorkflowsFixture(t *testing.T) []workflow.Info {
	t.Helper()
	store, err := workflow.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	plan := workflow.Plan{Name: subAgentWorkflowName, Stages: []workflow.Stage{{
		Name: "sub_agent", Kind: workflow.StageFanout, Task: "the sub_agent call s1",
		Over:     &workflow.ItemSource{List: []string{subAgentWorkflowName}},
		SubAgent: json.RawMessage(`{"task":"Scan the scout area","name":"scout","background":true}`),
	}}}
	status, err := store.Create(plan, "hash", time.Date(2026, 10, 5, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if status.Origin != workflow.OriginSubAgent {
		t.Fatalf("precondition: the store recorded origin %q, want %q", status.Origin, workflow.OriginSubAgent)
	}
	status.Phase = workflow.PhaseDone
	status.Stages[0].Phase = workflow.PhaseDone
	status.Stages[0].Items = []workflow.ItemStatus{{
		Key: testWorkflowKey, Label: subAgentWorkflowName, Phase: workflow.PhaseDone,
		Receipt: &workflow.Receipt{Status: workflow.StatusOK, Summary: subAgentWorkflowReport},
	}}
	if err := store.WriteStatus(status); err != nil {
		t.Fatal(err)
	}
	output, err := store.Path(status.ID, "items/"+testWorkflowKey+"/output.md")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, []byte(subAgentWorkflowReport+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir, err := store.Dir(status.ID)
	if err != nil {
		t.Fatal(err)
	}
	return []workflow.Info{{Status: status, Dir: dir}}
}

// A background sub_agent's workflow is listed under its delegation's name with its `sub_agent`
// origin and its one item counted on the engine's receipt; its detail offers no save-as-recipe and
// ^s says why; ⏎ on its one stage's row opens that stage's one item.
func TestWorkflowsViewShowsABackgroundSubAgent(t *testing.T) {
	t.Parallel()
	eng := &fakeEngine{workflowInfos: subAgentWorkflowsFixture(t)}
	m := newTestModelEng(t, eng, testOpts)
	m = step(t, m, tea.WindowSizeMsg{Width: 120, Height: 60})
	id := eng.workflowInfos[0].Status.ID

	m = openWorkflowsLine(t, m)
	assertPaneHas(t, m, subAgentWorkflowName, "· done", "· 1/1 items", "· "+id, "· sub_agent")

	m = workflowsKeyStep(t, m, keyEnter())
	if m.workflowsPane.level != workflowsAtDetail {
		t.Fatalf("level = %d after ⏎ on the list, want the detail", m.workflowsPane.level)
	}
	if c, _ := m.workflowsListContent(); c.hint != workflowsSubAgentHint {
		t.Errorf("the detail's legend = %q, want %q", c.hint, workflowsSubAgentHint)
	}
	if painted := strip(m.renderWorkflows()); strings.Contains(painted, "save as recipe") {
		t.Errorf("a background sub_agent's detail offers save-as-recipe:\n%s", painted)
	}

	m = step(t, m, keyCtrlS())
	if m.workflowsPane.naming {
		t.Error("^s opened the name row on a background sub_agent's workflow")
	}
	if note := lastNote(m); note != workflowSaveSubAgent {
		t.Errorf("^s noted %q, want %q", note, workflowSaveSubAgent)
	}

	m = workflowsKeyStep(t, m, keyEnter()) // on the stage's own row: its one item opens
	if m.workflowsPane.level != workflowsAtItem || m.workflowsPane.ref.item != 0 {
		t.Fatalf("pane = level %d ref %+v after ⏎ on the stage row, want its one item", m.workflowsPane.level, m.workflowsPane.ref)
	}
	assertPaneHas(t, m, "status: ok — "+subAgentWorkflowReport)
}

// A background sub_agent's list row is pinned whole: the name, the state, the item counted on the
// engine's receipt, the id and the origin — and a fan_out's row carries an empty origin cell, so
// the columns stay aligned.
func TestWorkflowsListRowNamesASubAgentOrigin(t *testing.T) {
	t.Parallel()
	info := subAgentWorkflowsFixture(t)[0]
	want := popupRow{subAgentWorkflowName, "· done", "· 1/1 items", "· " + info.Status.ID, "· sub_agent"}
	if got := workflowListRow(info, false); !slices.Equal(got, want) {
		t.Errorf("row = %q, want %q", got, want)
	}
	fanOut := workflowsFixture(t)[0]
	if got := workflowListRow(fanOut, false); got[len(got)-1] != "" {
		t.Errorf("a fan_out's origin cell = %q, want empty", got[len(got)-1])
	}
}

// A waiting background sub_agent's detail offers ^a and still no save-as-recipe.
func TestWorkflowsViewSubAgentAnswerHintOffersNoSave(t *testing.T) {
	t.Parallel()
	infos := subAgentWorkflowsFixture(t)
	id := infos[0].Status.ID
	eng := &fakeEngine{workflowInfos: infos}
	m := openWorkflowsLine(t, streamOneScreen(t, newTestModelEng(t, eng, testOpts)))
	waiting := domain.WorkflowPhaseEvent{Phase: domain.WorkflowWaiting, Workflow: id, Name: subAgentWorkflowName, Background: true}
	m = foldEvents(t, m, waiting)
	m = workflowsKeyStep(t, m, keyEnter())
	if c, _ := m.workflowsListContent(); c.hint != workflowsSubAgentAnswerHint {
		t.Errorf("the waiting detail's legend = %q, want %q", c.hint, workflowsSubAgentAnswerHint)
	}
}
