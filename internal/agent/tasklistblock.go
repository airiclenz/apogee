package agent

// The engine-owned TASK LIST BLOCK: the part of the standing system content (loop.go's
// standingSystem) that renders the model's own checklist — the list held on the engine and written
// only through the task_list tool (internal/tasklist, ADR 0072) — so a run that has been compacted
// still reads what it set out to do and what is left of it.
//
// Its position — after the delegate report block, AHEAD of the workspace context files' blocks,
// last of the engine's own because the list is model-authored text (ADR 0023's 2026-08-26
// forgery argument) — its fence (TaskListFence below) and the fact that it RIDES ALONG (ADR 0023
// §6 amendment, third addendum 2026-09-02) are one row of the standingBlocks table
// (standingblocks.go). An empty list renders "" as well, so a session whose model never called
// the tool costs nothing here.
//
// KV CACHE — the one thing that makes this block unlike the three around it. Every other part of
// the standing content is a per-session constant, so a server's prefix cache survives a whole
// session; this is the first ENGINE-OWNED block whose content CHANGES WITHIN a session, and every
// task_list call therefore invalidates the prefix from this block onward. That cost is accepted
// and recorded (ADR 0072): a model that re-reads its own checklist after a compaction is worth
// more than the re-encode of the standing tail, and a run that never calls the tool pays nothing
// because the block stays "".
//
// THE TAIL, under `stable-system-message` (ADR 0072 amendments of 2026-12-12 and 2026-12-27, ADR 0023
// amendment of 2026-12-12). With the live accessor on (the key, and Bypass off) the block renders ""
// and the list reaches the model outside the system message, which then never changes when the list
// does. While the conversation still shows the current list — the result of the task_list call that
// wrote it — that result is the model's copy and the request adds nothing (taskListShown). Once it is
// gone (pruned, folded away, rolled back) the same render rides the conversation's tail (taskListNote,
// stamped by stampRequestTail in loop.go): an engine note on a tool-result tail, a request-scoped note
// on a user or assistant tail. The note is no part of the conversation, so each request that carries it
// differs from the next one from the note onward and a server reads that part again; that is why it
// goes out only when nothing else shows the list. The list is no ride-along part either way: a session
// with no prompt and no context files carries it too. Its bytes are counted where they ride: as
// conversation history while the result shows it, else as the tail row standingRenders adds, which
// ContextCost reports and the Budget reserves.

import (
	"strings"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/floor"
	"github.com/airiclenz/apogee/internal/tasklist"
)

// TaskListFence is the literal opening of the task list block's header line — the string a
// workspace context file would have to spell to pass its own prose off as the engine's checklist,
// and the prefix forgesStandingStructure (contextfiles.go) fences against.
//
// EXPORTED — and re-exported as apogee.TaskListFence — because it is the anchor a Driver's own
// tests find the block on the wire by (DelegateReportBlock's precedent, delegatereport.go):
// reading the bytes from here is what keeps those assertions from being a retyped copy that can
// drift. It is tasklist.Fence itself rather than a copy of it, so the render and the fence have
// exactly one author.
const TaskListFence = tasklist.Fence

// taskListBlock returns the rendered task list, or "" when this agent holds no tasks — the empty
// case being both the fresh session and every session whose model never calls the tool.
//
// The render lives in internal/tasklist, not here: the block, the tool's confirmation and the
// session snapshot all read one surface, so the text a model sees has a single author.
//
// Under `stable-system-message` it renders "" too: the list rides the tail (taskListNote). The skip is
// here, in the render, and never by dropping the standingBlocks row — the row's fence must stay on the
// list a workspace file is checked against.
func (a *Agent) taskListBlock() string {
	if a.stableSystem() {
		return ""
	}
	return a.tasks.Render()
}

// taskListNoteTopic is the engine-note topic the task list rides a request's tail under with
// `stable-system-message` on (taskListNote).
const taskListNoteTopic = "task list"

// taskListNote returns the task list as the request's tail carries it under `stable-system-message`
// — the list's own render, the bytes taskListBlock would otherwise put in the system message — and
// true, when the live accessor is on (the key, and Bypass off), the list holds a task and the
// conversation does not already show it (taskListShown); otherwise false.
//
// Its answer is the one the sending (stampRequestTail, carryTaskListOnRetry) and the accounting
// (standingRenders) share, so the list is never counted twice or left out. The one overlap is a
// task_list result being committed: its room is measured before the conversation holds it, so that
// measure counts the list both as the note and as the result.
func (a *Agent) taskListNote() (string, bool) {
	if !a.stableSystem() {
		return "", false
	}
	list := a.tasks.Render()
	if list == "" || a.taskListShown(list) {
		return "", false
	}
	return list, true
}

// taskListShown reports whether the conversation still shows the model list, the current list's
// render: the newest tool result that opens as a rendered list is that render, whole. A refused
// task_list call, a prune stub and every other result do not open with the fence and are passed over.
// Anything else in the way of a true reading answers false, which sends the note: a result that shows
// another list (the one that wrote this list is gone), one a Reaction, redaction or the clamp changed,
// and one over the size the tool-result cap trims at (floor.ToolResultOverCap).
//
// The Budget is read over no standing rows (budgetOf), because the standing render asks this very
// question; the cap reads only the window, the reply reserve and the chars→token ratio, which the
// rows do not move.
func (a *Agent) taskListShown(list string) bool {
	for i := a.conv.Len() - 1; i >= 0; i-- {
		m := a.conv.At(i)
		if m.Role != domain.RoleTool || !strings.HasPrefix(m.Content, TaskListFence) {
			continue
		}
		return m.ContentWithoutAdvice() == list && !floor.ToolResultOverCap(a.budgetOf(nil), m.Content)
	}
	return false
}
