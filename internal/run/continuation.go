package run

import (
	"context"
	"fmt"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/airiclenz/apogee/internal/agent"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/session"
	"github.com/airiclenz/apogee/internal/undo"
)

// The one continuation of a cut-off final reply (Spec.ContinueCutOff; ADR 0046, amendment of
// 2026-12-19). It is an ordinary second Exchange of the same Agent: the runner submits one more user
// message, as a human reading a cut answer would, and the engine knows nothing of it.

// continuationPrompt is the user message a continuation submits. It is model-visible text apogee
// adds to a run, so its wording is part of the recorded decision.
const continuationPrompt = "Your last reply was cut off at the output limit. " +
	"Continue from where it stopped; do not repeat it."

// cutTwiceFaultFormat is the fault of a run whose continuation was cut off too: %d is the output cap
// apogee set (Agent.OutputCap). It names the remedy in the words the engine's own cut-off faults use.
const cutTwiceFaultFormat = "reply hit the output cap apogee set (%d tokens), and its one continuation " +
	"was cut off too — the work was cut off, not finished; raise max-output-tokens: for this server " +
	"or narrow the task"

// drive is how one drive of the Agent to a boundary ended.
type drive struct {
	// step is the boundary the last Turn returned at.
	step domain.StepResult
	// stop names the budget that ended the drive, nil when none did.
	stop *BudgetStop
	// err is the loop's own failure.
	err error
}

// continuation is what continuing a cut-off final reply needs of the Firing around it.
type continuation struct {
	agent   *agent.Agent
	tap     *eventTap
	journal *undo.Journal
	// live is the Firing's Event journal, nil when the run keeps none.
	live    LiveJournal
	budget  Budget
	elapsed func() time.Duration
}

// isOwed reports whether first ended on a reply the run continues: a cut-off answer, on a run
// nobody has cancelled since.
func (c continuation) isOwed(ctx context.Context, first drive) bool {
	return ctx.Err() == nil && c.endedCutOff(first)
}

// endedCutOff reports whether d closed its Exchange on an answer cut off at the output cap, and
// nothing else — no fault, cancel or budget — ended it.
func (c continuation) endedCutOff(d drive) bool {
	return d.err == nil && d.stop == nil &&
		d.step.Status == domain.StatusExchangeComplete && !d.step.Faulted &&
		c.tap.isCutOff()
}

// run continues the cut-off reply first ended on, once, and returns how the Firing ended and whether
// the continuation was submitted. The budget is checked before anything is sent: a run with no room
// left for another Turn stops there, on that budget. A continuation whose own reply is cut off as
// well ends the run faulted, and that fault reaches every observer as an ErrorEvent, as the
// engine's own cut-off faults do; the caller reads it off the returned fault text.
func (c continuation) run(ctx context.Context, first drive) (last drive, fault string, isSubmitted bool) {
	if stop := c.budget.reached(first.step.TurnIndex+1, c.elapsed); stop != nil {
		first.stop = stop
		return first, "", false
	}
	if err := c.agent.Submit(domain.UserInput{Text: continuationPrompt}); err != nil {
		first.err = fmt.Errorf("apogee: submit the continuation of a cut-off reply: %w", err)
		return first, "", false
	}

	// One prompt, one undo step: the continuation's writes join the group of the Exchange it goes on
	// from, so `apogee undo` still puts the whole run back in one confirm.
	c.journal.JoinNextGroup()
	c.tap.carryCutReply()
	c.tap.scrollback.appendText(session.EntryKindUser, continuationPrompt, domain.EventBase{})
	if c.live != nil {
		c.live.Prompt(continuationPrompt, false)
	}

	last = runWithin(ctx, c.agent, c.budget, c.elapsed)
	if !c.endedCutOff(last) {
		return last, "", true
	}
	last.step.Faulted = true
	fault = fmt.Sprintf(cutTwiceFaultFormat, c.agent.OutputCap())
	c.tap.Emit(domain.ErrorEvent{
		EventBase: domain.EventBase{Turn: last.step.TurnIndex},
		Source:    "loop",
		Err:       fault,
	})
	return last, fault, true
}

// joinReplies puts a cut-off reply and its continuation back together. A model that goes on in a new
// message rarely repeats the space the cut fell on, so a line break stands at the seam unless either
// side already has whitespace there: two words are never run together.
func joinReplies(first, rest string) string {
	if first == "" || rest == "" {
		return first + rest
	}
	before, _ := utf8.DecodeLastRuneInString(first)
	after, _ := utf8.DecodeRuneInString(rest)
	if unicode.IsSpace(before) || unicode.IsSpace(after) {
		return first + rest
	}
	return first + "\n" + rest
}
