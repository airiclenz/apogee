package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/airiclenz/apogee"
	"github.com/airiclenz/apogee/internal/boundedio"
	"github.com/airiclenz/apogee/internal/config"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/eventjson"
	"github.com/airiclenz/apogee/internal/format"
	"github.com/airiclenz/apogee/internal/notice"
	"github.com/airiclenz/apogee/internal/probe"
	"github.com/airiclenz/apogee/internal/run"
	"github.com/airiclenz/apogee/internal/sanitize"
	"github.com/airiclenz/apogee/internal/session"
	"github.com/airiclenz/apogee/internal/skills"
	"github.com/airiclenz/apogee/internal/title"
	"github.com/airiclenz/apogee/internal/tools"
	"github.com/airiclenz/apogee/internal/tui"
)

// ----------------------------------------------------------------------------
// Exit codes
// ----------------------------------------------------------------------------

// The process exit codes `apogee headless` distinguishes — apogee's first distinct-exit-code
// convention, introduced here deliberately. A script driving an unattended prompt has to tell
// "the model ran and it went wrong" from "the model never got the chance", and a single non-zero
// code cannot: the first is an outcome to read, the second is an invocation to fix. Everything
// else in the binary still exits 0 or 1, which is exactly what the default below preserves.
const (
	// exitRunFailed is a run that STARTED and did not finish: a model or tool failure, a
	// cancellation, or a record that could not be saved. Whatever the run managed is on stdout.
	exitRunFailed = 1
	// exitNotStarted is a run that never began: a usage mistake, a configuration this host
	// cannot honour, or a mode a headless run may not use. Nothing was sent and nothing saved.
	exitNotStarted = 2
	// exitRunFaulted is a run that started and reached its boundary, but whose final Turn the
	// engine ABANDONED, or whose final reply was cut off at its output cap twice, the reply and its
	// one continuation: whatever is on stdout is the run's last words, not its answer. It is a
	// third thing a script must tell apart — the run did not fail (its record saved, its Turns
	// did their work) and it did not answer either, so neither 0 nor 1 says what happened.
	exitRunFaulted = 3
	// exitBudgetStop is a run that started and was stopped at a Turn boundary by a budget the user
	// set (--max-turns, --max-wall-time or their keys): its finished Turns stand and its record is
	// saved, but the Exchange was cut short, or its cut-off reply had no room left to be continued, so it
	// is neither a completion nor a failure.
	exitBudgetStop = 4
)

// exitError carries the process exit code an error asks the binary to end with. RunE returns it
// like any other error — main's error path reads the code back off it — so a deferred teardown
// (the Confiner's Close, above all) still runs; calling os.Exit inside a command body would skip
// every one of them.
//
// The hard SECOND interrupt (hardExit, watchSecondInterrupt) is the one deliberate exception in
// this command, and it is not a hole in the rule: a human pressing Ctrl-C twice is asking for the
// wind-down ITSELF to stop, so that path skips the deferred teardown on purpose — no confinement
// Close, no Reaction drain, no closing frame — and every other exit in this file still travels as
// an error through here.
type exitError struct {
	code int
	err  error
}

// Error reports the wrapped error's message: the code is for the process, never for the reader.
func (e exitError) Error() string { return e.err.Error() }

// Unwrap exposes the wrapped error so errors.Is/As see straight through the code.
func (e exitError) Unwrap() error { return e.err }

// notStarted marks err as a refusal that stopped the run before it began (exit 2).
func notStarted(err error) error { return exitError{code: exitNotStarted, err: err} }

// runFailed marks err as the failure of a run that had already started (exit 1).
func runFailed(err error) error { return exitError{code: exitRunFailed, err: err} }

// exitCodeFor reports the exit code an error asks for: the code carried by an exitError anywhere
// in its chain, else 1 — the code every command exited with before headless existed, so nothing
// that does not opt in can have its exit status moved by this mechanism.
func exitCodeFor(err error) int {
	var carrier exitError
	if errors.As(err, &carrier) {
		return carrier.code
	}
	return 1
}

// ----------------------------------------------------------------------------
// The headless command
// ----------------------------------------------------------------------------

// headlessDeps is what `apogee headless` takes from its host rather than deciding for itself: the
// runner the composed Firing is handed to, and the constructor of the confinement backend the run
// is fenced by. `apogee headless` is a thin CLI over internal/run — argument parsing and exit
// codes, not a second runner (ADR 0033, decision 6) — and the runner is the point a test of the
// CLI's own decisions observes from outside, so prompt resolution, composition, output routing and
// exit codes are all provable without a live model. Both are properties of the MACHINE and the
// PROCESS the command happens to run in — what a backend can enforce depends on the kernel — so
// they are dependencies a test injects through newHeadlessCommandWith, never seams it swaps under
// the whole package.
//
// A nil field is the production value, resolved where it is used and never at construction: a nil
// runner is run.Once, which headlessRunner wraps like any other; a nil confiner
// lets the Driver host build the production backend when the run opens it (openDriverHost).
type headlessDeps struct {
	// runner is what the Firing runs through once its gates have passed (firingInputs.runner).
	runner func(context.Context, run.Spec) (run.Result, error)
	// confiner builds this host's confinement backend, once per run.
	confiner func() apogee.Confiner
}

// hardExit is the seam onto os.Exit, and the only place in this binary's headless path that may
// reach it (the exitError rule above says why). It exists so the second-interrupt watch is
// provable: a test that could not replace it would end the test binary instead of asserting on
// the code it asked for. Production never reassigns it.
var hardExit = os.Exit

// interruptSignals is the seam onto the SECOND-interrupt registration: the same two signals
// signal.NotifyContext already watches, delivered a second time to a channel of this command's
// own, because the context can only be cancelled once and the second press has to be visible as
// an event rather than as a state.
//
// It is a variable for the reason hardExit is: a test cannot raise a real SIGTERM at this process
// without ending the suite it runs in, so the whole watch — count to two, print, exit hard —
// would otherwise be unassertable. Replacing it hands the test the very channel the watch reads.
// Production never reassigns it.
var interruptSignals = func(ch chan<- os.Signal) (stop func()) {
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	return func() { signal.Stop(ch) }
}

// secondInterruptNotice is the whole of what a hard exit says on its way out. It goes to stderr,
// never to the stream: the exit writes no `run_finished` — there is no run left to finish — so the
// one honest place to say what happened is the channel the human is watching.
const secondInterruptNotice = "apogee headless: second interrupt — exiting without waiting for the run"

// watchSecondInterrupt ends the PROCESS on a second interrupt, and does nothing at all on the
// first: that one is already the polite stop, cancelling the run's context so the Firing unwinds
// with its record saved, its stderr prose printed and its closing frame written.
//
// The second press is a different request. Under `--format json` the wind-down can take real time
// — a Turn that has to notice the cancellation, a record to write, Reactions draining on their five
// second grace — and a human watching a stream that has stopped moving has no way to tell a slow
// teardown from a wedged one. So the second press is taken literally: one line on stderr and
// [hardExit], skipping every deferred teardown in this command (ADR 0075 decision 9). Nothing is
// half-done that was not already half-done by the first interrupt; what is lost is the tidying.
//
// It ends with the run — done is closed as [runHeadlessBody] returns — so a run that finishes
// normally leaves no goroutine listening for a signal nobody will send. Text mode registers none
// of this: its stdout is prose a reader can simply stop reading, and a second Ctrl-C there has
// always been the terminal's own affair.
func watchSecondInterrupt(sigs <-chan os.Signal, done <-chan struct{}, errOut io.Writer) {
	select {
	case <-sigs:
	case <-done:
		return
	}
	select {
	case <-sigs:
		_, _ = fmt.Fprintln(errOut, secondInterruptNotice)
		hardExit(exitRunFailed)
	case <-done:
	}
}

// narrationSink is the headless Driver's own EventSink: the live view of an unattended run under
// `--format text`. It prints one stderr line per [domain.PruneEvent], per
// [domain.MalformedChunksEvent], per [domain.ReasoningCutEvent], per [domain.RefClippedEvent], per
// [domain.UpstreamSwitchedEvent], per [domain.UpstreamLoadingEvent] and per [domain.SnapshotEvent],
// one per tool call and tool result at Depth 0, and one per sub-agent lifecycle boundary — and
// forwards every Event, its own
// included, to whatever sink it wraps (nil ⇒ nothing to forward to). A zero-value inner is the
// normal case — a bare headless run composes no sink of its own — and the wrap still matters,
// because run.Once installs its tap AROUND this one rather than instead of it (run.Spec).
//
// It lives here, in the command, rather than in internal/run's eventTap, because internal/run is
// also the DAEMON's Firing path (daemonfire.go): a print there would put a line on a daemon's
// stderr on every Firing, for a human who is not watching. The record keeps the same facts either
// way — transcriptFold folds them — so this sink is the live view alone. stdout is untouched: the
// answer is still the one thing written there, at the end (TestHeadlessAnswerLandsOnTheProcessStdout).
//
// The lines are narration, not the run's outcome, so they read as arrows rather than as the
// post-hoc block's sentences:
//
//	→ <tool> <summary>           a tool call, the summary being the call's first string argument
//	← <tool> ok                  its result
//	← <tool> error: <first line> its result, when the tool failed
//	sub-agent <name>: started    a delegation's child began running
//	sub-agent <name>: finished   ... reached its boundary, the human's cancel included (ADR 0088)
//
// Depth gating is per line family. Tool lines print at Depth 0 only: a child's calls are its own
// business, and the sub-agent lines stand in for them. The sub-agent lines print at Depth 1 —
// the engine stamps a phase and a rename with the CHILD's identity (dispatch.go's
// emitSubAgentPhase), one level below the Depth-0 sub_agent call whose id they carry — so a
// grandchild's phases are as silent as its calls. The prune line has no depth gate, unchanged: a
// child's pruning pass shrinks a window the human never sees otherwise. Nor has the malformed-chunk
// line (the event's own Notice sentence): a child's reply that lost text feeds the answer the
// parent hands back, so the human is owed the line whichever run's stream dropped the chunks.
// The reasoning-cut line (ADR 0050, amendment 2026-12-24) is the event's own Notice sentence with
// no depth gate either: a cut reply shows no text at all, so without the line the time it took
// would go unexplained, whichever run's reply was cut.
// The reference-clip line is the event's own Notice sentence too, escape-stripped to one line
// because its Ref is the reference as the user wrote it: a reference that entered the
// conversation clipped is read only in part, and an unattended run owes the human that fact.
// The Server fallback line (ADR 0105) is the switch event's own Notice sentence too, with no depth
// gate — a seat switches once however many agents share it, and an unrouted child's fault moves the
// run's own seat — escape-stripped to one line because the server names and the model id it carries
// come from the config file and a server's own model list: a run that finished on another server
// than the one it started on owes the human which, and why.
// The undo snapshot line is the snapshot event's own Notice sentence, with no depth gate either — a
// delegate's mutating call waits on a capture just as the parent's does — escape-stripped to one
// line because the skipped sentence names workspace file names. It names no key: the TUI's note
// adds how to stop the run, and an unattended run has no keyboard to add it for.
//
// It prints for a prune and NOTHING for a [domain.ReactionFiredEvent], deliberately: a Floor guard
// repairing the model's own failure is engine behaviour rather than news for the human who is not
// watching, so it stays in the TUI's hidden debug view and off this stderr (ADR 0071). It is
// still forwarded, like every other Event.
//
// quiet switches the printing half off and leaves the forwarding half exactly as it was. It is what
// `--format json` asks for: there the same Events are already on stdout as their own lines, and
// each stderr sentence would be the one fact told twice in two vocabularies (ADR 0075 decision 6).
// The sink is still WRAPPED under json rather than dropped, because dropping it would drop the
// forward every observer behind it depends on — the Reaction Runner included.
//
// It is installed as a POINTER: the sub-agent lines name a delegation that only the earlier
// sub_agent call Event carried, so the sink remembers each Depth-0 call under its id (calls) and a
// value receiver would forget it on the next Emit. The result line needs no such memory — the
// [domain.ToolResultEvent] names its tool itself. Emit is never called concurrently: the engine
// serializes emission on its side ([domain.EventSink]).
type narrationSink struct {
	inner domain.EventSink
	out   io.Writer
	quiet bool
	// calls remembers every Depth-0 call seen, by id, for the one fact a later Event does not
	// carry: a sub_agent call's delegation display name, which the phase line needs. Nil until the
	// first call, so a zero value is usable.
	calls map[string]narratedCall
}

// narratedCall is what the sink keeps of one Depth-0 tool call once its Event has gone by.
type narratedCall struct {
	// name is the delegation's display name, for a sub_agent call: the `name` argument the model
	// gave, or the one a later [domain.SubAgentNamedEvent] handed it. Empty means neither has
	// landed, and the phase line falls back to the call id.
	name string
}

// Emit narrates the Event — unless quiet, which forwards and says nothing — then forwards to the
// sink it wraps whatever it printed. The prune's two numbers are rendered verbatim, worded as
// every other Driver words them (internal/tui's transcript.addPrune, internal/run's
// transcriptFold.fold), so one pruning pass reads the same on a terminal, in a session record and
// in a scrollback.
func (s *narrationSink) Emit(e domain.Event) {
	if !s.quiet {
		s.narrate(e)
	}
	if s.inner != nil {
		s.inner.Emit(e)
	}
}

// narrate prints the one line an Event earns, or nothing: the depth gates and the line shapes are
// the ones on the type.
func (s *narrationSink) narrate(e domain.Event) {
	switch ev := e.(type) {
	case domain.PruneEvent:
		_, _ = fmt.Fprintln(s.out, ev.Notice())
	case domain.MalformedChunksEvent:
		_, _ = fmt.Fprintln(s.out, ev.Notice())
	case domain.ReasoningCutEvent:
		_, _ = fmt.Fprintln(s.out, ev.Notice())
	case domain.RefClippedEvent:
		_, _ = fmt.Fprintln(s.out, sanitize.StripEscapesToLine(ev.Notice()))
	case domain.UpstreamSwitchedEvent:
		_, _ = fmt.Fprintln(s.out, sanitize.StripEscapesToLine(ev.Notice()))
	case domain.UpstreamLoadingEvent:
		_, _ = fmt.Fprintln(s.out, sanitize.StripEscapesToLine(ev.Notice()))
	case domain.SnapshotEvent:
		if notice := ev.Notice(); notice != "" {
			_, _ = fmt.Fprintln(s.out, sanitize.StripEscapesToLine(notice))
		}
	case domain.ToolCallEvent:
		if ev.Depth != 0 {
			return
		}
		s.remember(ev.Call)
		line := "→ " + ev.Call.Tool
		if summary := narrationLine(firstStringArgument(ev.Call.Arguments)); summary != "" {
			line += " " + summary
		}
		_, _ = fmt.Fprintln(s.out, line)
	case domain.ToolResultEvent:
		if ev.Depth != 0 {
			return
		}
		_, _ = fmt.Fprintln(s.out, s.resultLine(ev))
	case domain.SubAgentPhaseEvent:
		if ev.Depth != 1 {
			return
		}
		_, _ = fmt.Fprintf(s.out, "sub-agent %s: %s\n", s.subAgentName(ev.CallID), ev.Phase)
	case domain.SubAgentNamedEvent:
		if ev.Depth != 1 {
			return
		}
		if call, ok := s.calls[ev.CallID]; ok {
			call.name = sanitize.StripEscapesToLine(ev.Name)
			s.calls[ev.CallID] = call
		}
	}
}

// remember files a Depth-0 call under its id, reading the delegation name off a sub_agent call's
// arguments while the bytes are at hand. A name that fails to decode is simply absent, and the
// phase line falls back to the id.
func (s *narrationSink) remember(call domain.ToolCall) {
	if s.calls == nil {
		s.calls = make(map[string]narratedCall)
	}
	var remembered narratedCall
	if call.Tool == tools.SubAgentToolName {
		var args tools.SubAgentArgs
		if err := json.Unmarshal(call.Arguments, &args); err == nil {
			remembered.name = sanitize.StripEscapesToLine(args.Name)
		}
	}
	s.calls[call.ID] = remembered
}

// resultLine words one Depth-0 result: `← <tool> ok`, or `← <tool> error: <first line>` for a
// failed call — `← <tool> error` when the failure carried no text at all, rather than a colon with
// nothing after it. The tool is the one the Event names (ToolResultEvent.Tool — the resolved name
// the engine dispatched, stamped at the commit point), so the line needs nothing from the call that
// went by. The first line is the first line the COMMAND wrote: a terminal or python_exec result
// opens with a `cwd:` line the tool writes for the model, and that comes off first
// (domain.StripCwdLine — the one strip the TUI's card shares) so the narration never reads
// `← terminal error: cwd: /ws`. A result stamped with no tool name — a stub driving the sink with a
// bare result, or a slot the engine never resolved — is named by its id alone, so the line still
// says which result it is.
func (s *narrationSink) resultLine(ev domain.ToolResultEvent) string {
	result := ev.Result
	if ev.Tool == "" {
		return "← " + result.CallID
	}
	if !result.IsError {
		return "← " + ev.Tool + " ok"
	}
	first, _, _ := strings.Cut(domain.StripCwdLine(result.Content), "\n")
	if first = narrationLine(first); first == "" {
		return "← " + ev.Tool + " error"
	}
	return "← " + ev.Tool + " error: " + first
}

// subAgentName is what a phase line calls the delegation the sub_agent call callID spawned: the
// name the call gave, else the one the naming call handed it since, else the id itself.
func (s *narrationSink) subAgentName(callID string) string {
	if call, ok := s.calls[callID]; ok && call.name != "" {
		return call.name
	}
	return callID
}

// narrationLine makes an untrusted string safe and short enough to stand beside an arrow: escape
// sequences and line breaks out (sanitize.StripEscapesToLine — a model-supplied argument or a
// tool's error text is exactly the text that must not forge a second line), whitespace trimmed,
// and the rest clipped to the sub-agent line's own rune budget, ellipsis included.
func narrationLine(text string) string {
	return clipSubAgentTask(strings.TrimSpace(sanitize.StripEscapesToLine(text)))
}

// firstStringArgument returns the value of the first string-valued top-level member of a tool
// call's argument object, in the order the object was WRITTEN — which is the order the model
// chose, and for every workspace tool the path or command comes first. The empty string means
// there is none: no object, no members, or none whose value is a string. The tokens are walked
// rather than the object unmarshalled because a map would lose that order, and a nested object or
// array in an earlier member is skipped as a whole value rather than descended into.
func firstStringArgument(arguments json.RawMessage) string {
	dec := json.NewDecoder(bytes.NewReader(arguments)) //nolint:forbidigo // decodes in-memory bytes
	if open, err := dec.Token(); err != nil || open != json.Delim('{') {
		return ""
	}
	for dec.More() {
		if _, err := dec.Token(); err != nil {
			return ""
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return ""
		}
		if len(value) == 0 || value[0] != '"' {
			continue
		}
		var text string
		if err := json.Unmarshal(value, &text); err != nil {
			return ""
		}
		return text
	}
	return ""
}

// The two values `--format` accepts, and the whole of what this command offers a caller who is not
// a human: text is the prose path this command has always had, and json is the versioned JSONL
// Event lines of ADR 0075, which replace stdout entirely rather than decorating it.
const (
	formatText = "text"
	formatJSON = "json"
)

// errHeadlessNoPrompt is the usage refusal when neither the argument nor stdin carries anything.
// A headless run cannot ask what the user meant, so an empty prompt is refused rather than sent.
var errHeadlessNoPrompt = errors.New(
	"apogee headless: no prompt — pass it as an argument (apogee headless \"...\") or pipe it on stdin")

// maxHeadlessPromptBytes caps the prompt read from stdin. A real prompt — a task file, a heredoc —
// is kilobytes; the cap is there so piping the wrong thing (a log, a binary) fails at once with
// the reason rather than filling memory and then the model's window.
const maxHeadlessPromptBytes = 16 << 20

// errHeadlessPromptTooLarge is the usage refusal for a stdin prompt past maxHeadlessPromptBytes.
var errHeadlessPromptTooLarge = fmt.Errorf(
	"apogee headless: the prompt on stdin is over the %d MiB cap — pass a shorter prompt",
	maxHeadlessPromptBytes>>20)

// newHeadlessCommand builds `apogee headless` — one prompt, one unattended run, printed to
// stdout with a meaningful exit code. It is the second Driver over the embeddable engine (ADR
// 0031) and the tripwire that makes a TUI-welded capability visible: everything it needs comes
// from internal/run, and anything it cannot reach from there is a capability that has grown into
// the UI by mistake.
//
// The Firing posture is not this command's to choose — run.Once imposes it (ADR 0033, decision
// 2): a fail-safe denier in place of an Approver, no ask_user and no present_document, and no
// state carried between runs. What is left for the CLI is exactly what a CLI owns: which prompt,
// which binding, which mode, whether to save, and what the shell learns from the exit status.
func newHeadlessCommand() *cobra.Command {
	return newHeadlessCommandWith(headlessDeps{})
}

// newHeadlessCommandWith is newHeadlessCommand with the host's runner and Confiner constructor
// stated by the caller (headlessDeps). It is the door a test comes through: a stubRunner that
// records the composed run.Spec, a fakeConfiner whose capability matrix the test dictates, or the
// real run.Once against a scripted upstream — none of which needs a package var swapped for the
// test's duration. Production comes through newHeadlessCommand, whose zero deps resolve to the
// production values.
func newHeadlessCommandWith(deps headlessDeps) *cobra.Command {
	var opts config.Options
	var noSave bool
	var outputFormat string
	var seams bool
	var recipe string

	cmd := &cobra.Command{
		Use:   "headless [prompt]",
		Short: "Run one prompt to completion without a UI and print the answer",
		Long: "apogee headless runs a single prompt to completion with nobody watching and\n" +
			"prints the answer to stdout. Give the prompt as the argument, or pipe it on\n" +
			"stdin; an empty prompt is a usage error.\n\n" +
			"The run is unattended, so it never asks: every gated action is refused rather\n" +
			"than parked (the count is reported), ask_user and present_document are not\n" +
			"registered, and no MCP server is contacted. Only two modes make sense here and\n" +
			"only two are accepted — plan (the default: read-only except its own scratch dir)\n" +
			"and auto (confined and unattended); ask-before and allow-edits both exist to\n" +
			"consult a human. Auto is refused on a host whose confinement backend cannot fence\n" +
			"the filesystem: there the fallback is approval, and there is nobody here to\n" +
			"approve.\n\n" +
			"Settings resolve exactly as a session's do — flag over APOGEE_* environment over\n" +
			"config.yaml — so a headless run has the shape a session on this host would have.\n" +
			"The run is saved to ~/.apogee/sessions like any other session and shows up in\n" +
			"/sessions; pass --no-save to run it and record nothing.\n\n" +
			"The answer goes to stdout and everything else to stderr, so a pipeline reads\n" +
			"only the model's text. A run that delegated states each sub-agent's context\n" +
			"fill on a stderr line of its own, ahead of the closing summary — each child\n" +
			"fills a window the run's own figures say nothing about. Pass --format json to\n" +
			"make stdout the versioned JSONL Event lines instead — one object per engine\n" +
			"event, bracketed by a run_started/run_finished pair.\n\n" +
			"--recipe <id> runs that recipe skill as a blocking workflow instead: the\n" +
			"argument, when given, is the text its inputs bind from (stdin is not read),\n" +
			"a required input it leaves unbound refuses the run, and every ask stage takes\n" +
			"its default, which its result line says. The model then answers over the\n" +
			"result lines.\n\n" +
			"--max-turns and --max-wall-time bound the run; APOGEE_HEADLESS_MAX_TURNS,\n" +
			"APOGEE_HEADLESS_MAX_WALL_TIME and the headless-max-turns: and\n" +
			"headless-max-wall-time: keys set them too. Each is checked only between turns,\n" +
			"so a running turn always finishes, and a run past either stops there, saves\n" +
			"its record and names the budget on stderr.\n\n" +
			"A final reply cut off at the model's output cap is continued once: the run asks\n" +
			"for the rest and prints both parts. No key or flag turns this off; a budget\n" +
			"with no room left for another turn stops the run instead.\n\n" +
			"Exit codes: 0 the run\n" +
			"completed, 1 the run started and failed (model or tool error, cancellation, a\n" +
			"record that would not save, a --recipe workflow that did not run, stopped,\n" +
			"failed or blocked on every fan-out item), 2 the run never started (usage,\n" +
			"configuration, a refused mode, a server that did not answer), 3 the run started\n" +
			"but its final turn was abandoned, or its answer was cut off at the output cap\n" +
			"twice (stdout holds its last text, not an answer; the record is saved),\n" +
			"4 the run stopped between turns at its --max-turns or --max-wall-time budget\n" +
			"(the record is saved).",
		Args:          headlessArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runHeadless(cmd, args, &opts, noSave, recipe, outputFormat, seams, deps)
		},
	}

	// A flag Cobra itself rejects — an unknown name, a value it cannot parse — is a usage mistake,
	// and every usage mistake this command makes is exit 2. Cobra parses flags BEFORE it calls RunE,
	// so the body below never sees that error and cannot mark it: this hook is the only point it
	// passes through. Without it `apogee headless --bogus x` would exit 1 and tell a script the run
	// had started and failed, which is the opposite of what happened.
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return notStarted(fmt.Errorf("apogee headless: %w", err))
	})

	flags := cmd.Flags()
	flags.StringVar(&opts.Endpoint, "endpoint", "", "OpenAI-compatible LLM server URL")
	flags.StringVar(&opts.StartupServer, "server", "",
		"name of the servers: entry to start on (default: the last one /server switched to)")
	// The claim beside the registration above: this command has the flag, so its startup refusal
	// may offer it as the fix. The commands that do not register it say APOGEE_SERVER instead.
	opts.ServerFlagBound = true
	flags.StringVar(&opts.Model, "model", "", "model name to request (default: the configured model)")
	flags.StringVar(&opts.Mode, "mode", string(domain.ModePlan),
		"autonomy mode for the run: plan | auto (an unattended run has nobody to ask)")
	flags.StringVar(&opts.Workspace, "workspace", "",
		"workspace root the file tools are scoped to (default: current directory)")
	flags.StringVar(&opts.ConfigDir, "config", "",
		"apogee home directory for config/library/sessions (default: ~/.apogee)")
	flags.BoolVar(&opts.Bypass, "bypass", false,
		"run with advise and shape Reactions of user or bench origin off; "+
			"Floor guards and structural reducers stay on (ADR 0076)")
	flags.BoolVar(&noSave, "no-save", false,
		"run the prompt and print the answer, but record no session")
	flags.IntVar(&opts.HeadlessMaxTurns, "max-turns", 0,
		"stop the run at the first Turn boundary past this many Turns (0: no budget)")
	flags.DurationVar(&opts.HeadlessMaxWallTime, "max-wall-time", 0,
		"stop the run at the first Turn boundary past this much wall-clock time, like 90m (0: no budget)")
	flags.StringVar(&outputFormat, "format", formatText,
		"what stdout carries: text (the answer) | json (the JSONL Event lines, ADR 0075)")
	flags.BoolVar(&seams, "seams", false,
		"also emit seam_closed lines (--format json only)")
	flags.StringVar(&recipe, "recipe", "",
		"run this recipe skill as a blocking workflow; the argument is the text its inputs bind from")

	return cmd
}

// refuseNegativeBudget refuses a negative run budget before anything is built. Only the flag can
// carry one this far: the file and environment layers refuse a negative budget at resolution,
// in their rows' own sentences, while the flag pass copies the parsed flag value unjudged — and a
// negative budget would stop the run before its first Turn could begin.
func refuseNegativeBudget(o config.Options) error {
	if o.HeadlessMaxTurns < 0 {
		return fmt.Errorf("apogee headless: --max-turns %d: want a Turn count of 0 or more "+
			"(0 sets no Turn budget)", o.HeadlessMaxTurns)
	}
	if o.HeadlessMaxWallTime < 0 {
		return fmt.Errorf("apogee headless: --max-wall-time %s: want a length of time of 0 or more "+
			"(0 sets no wall-time budget)", o.HeadlessMaxWallTime)
	}
	return nil
}

// headlessArgs is cobra.MaximumNArgs(1) with this command's exit convention attached. The argument
// count is validated by Cobra before RunE runs, exactly like the flags, so the refusal has to carry
// the code out from here or it would leave as a bare error and exit 1. The hint is worth the extra
// clause: an unquoted multi-word prompt is the way this mistake is actually made.
func headlessArgs(cmd *cobra.Command, args []string) error {
	if err := cobra.MaximumNArgs(1)(cmd, args); err != nil {
		return notStarted(fmt.Errorf(
			"apogee headless: %w — the prompt is a single argument, so quote it", err))
	}
	return nil
}

// runHeadless is the command's exit funnel: it reads the requested format, drives the body once,
// and — under json — writes the closing frame on whichever path the body left by.
//
// The funnel exists because ADR 0075 decision 5 promises EXACTLY ONE `run_finished` on every exit
// path, and the body has seventeen of them: eleven `notStarted` refusals, a failed run, a --recipe
// workflow that failed, an abandoned final Turn, a budget stop and a success. Writing the frame at
// each would be seventeen chances to forget one, and
// a consumer would meet the omission as an empty stdout it has to interpret. Funnelling makes the
// promise structural instead, and leaves the body's own control flow — and therefore the text
// path's every byte — exactly as it was.
//
// An unknown format is refused in TEXT mode: no stream exists yet to carry the refusal, and a
// JSONL stream whose single line said "that is not a format" would be a worse answer than the
// prose every other usage mistake gets. Cobra has already parsed the flag by the time this runs,
// so this is the only point that can judge its VALUE (an unknown flag NAME is the FlagErrorFunc's).
//
// `--seams` is the same class of mistake when it arrives without `--format json`: the flag opts the
// Event lines into the seam_closed kind (eventjson.Options.Seams), and the text path has no Event
// lines for it to reach. It is refused here rather than silently ignored, because a caller who
// asked for seam lines and got prose would read the silence as "the run closed no seams".
func runHeadless(
	cmd *cobra.Command,
	args []string,
	opts *config.Options,
	noSave bool,
	recipe string,
	outputFormat string,
	seams bool,
	deps headlessDeps,
) error {
	switch outputFormat {
	case formatText:
		if seams {
			return notStarted(errors.New("apogee headless: --seams needs --format json"))
		}
		_, err := runHeadlessBody(cmd, args, opts, noSave, recipe, nil, deps)
		return err
	case formatJSON:
		// Disarmed BEFORE the first line is written, and only on this branch: from here on a
		// consumer that walks away breaks the STREAM rather than the process (sigpipe_unix.go).
		// The text path keeps the default disposition it has always had, where dying at a closed
		// pipe is the right and expected behaviour for a program whose stdout is its prose.
		ignoreSIGPIPE()
		// Report is the stream's only word about its own failure, and it is spent on stderr rather
		// than on the stream: whatever broke is the stdout the lines were being written to, so the
		// stream is precisely the channel that cannot carry the news. The Writer calls it once —
		// the FIRST write error and nothing after it (internal/eventjson) — so a consumer that
		// closed the pipe early sees one line, not one per Event the run had left to emit. The run
		// itself continues to its own end and keeps its own exit code: a run that has already
		// edited files is not half-killed because a reader walked away.
		lines := eventjson.New(cmd.OutOrStdout(), eventjson.Options{
			Report: func(err error) {
				cmd.PrintErrln("apogee headless: event lines stopped — " + err.Error())
			},
			Seams: seams,
		})
		res, err := runHeadlessBody(cmd, args, opts, noSave, recipe, lines, deps)
		lines.RunFinished(runFinishedFrame(res, err))
		return err
	default:
		return notStarted(fmt.Errorf(
			"apogee headless: --format %s is not an output format (use --format text or --format json)",
			outputFormat))
	}
}

// runFinishedFrame composes the closing frame from what the run reached and the error it left by.
// It is the one place the stream's exit code is decided, and it deliberately does NOT ask
// exitCodeFor on a nil error: that helper answers 1 for "an error carrying no code", which is the
// right default for an error and the exact opposite of the truth for a run that succeeded.
func runFinishedFrame(res run.Result, err error) eventjson.RunFinished {
	frame := eventjson.RunFinished{
		Turns:        res.Turns,
		Denied:       res.Denied,
		Faulted:      res.Faulted,
		Fault:        res.Fault,
		Title:        res.Title,
		FinalText:    res.FinalText,
		Wrote:        res.Wrote,
		ContextFiles: contextFilesFrame(res.ContextFiles),
		ContextCost:  contextCostFrame(res.ContextCost),
		UndoNote:     res.UndoNote,
		// The RECORD, not the run: --no-save leaves SessionID empty on a run that carried an id
		// all along, and this is what a consumer reads before it feeds an id to `apogee undo`.
		Saved:     res.SessionID != "",
		Usage:     usageFrame(res.Usage, res.Currency),
		SubAgents: subAgentFrames(res.SubAgents, res.Currency),
		// The measured Turn-1 context beside the estimate above: the event's own per-call
		// figures for the run's first call (run.Result.Turn1Usage), zero when none landed.
		Turn1PromptTokens:       res.Turn1Usage.PromptTokens,
		Turn1CachedPromptTokens: res.Turn1Usage.CachedPromptTokens,
		CutOff:                  res.CutOff,
	}
	// The budget that stopped the run, restated from internal/run's own report; nil, written `null`,
	// on every run no budget stopped.
	if stop := res.BudgetStop; stop != nil {
		frame.BudgetStop = &eventjson.BudgetStop{Budget: stop.Budget, Limit: stop.Limit}
	}
	if err != nil {
		frame.ExitCode = exitCodeFor(err)
		text := err.Error()
		frame.Error = &text
	}
	return frame
}

// contextFilesFrame restates run.Result.ContextFiles in the frame's own types. The mapping is
// mechanical and lives here rather than in internal/eventjson because that package renders the
// engine's Events and must not reach into internal/run to compose a frame (ADR 0075: the frames
// are the Driver's to fill).
func contextFilesFrame(report domain.ContextFilesReport) eventjson.ContextFiles {
	var files []eventjson.ContextFileNote
	for _, note := range report.Files {
		files = append(files, eventjson.ContextFileNote{Name: note.Name, Bytes: note.Bytes, Err: note.Err})
	}
	return eventjson.ContextFiles{
		Files:          files,
		StandingTokens: report.StandingTokens,
		SystemShare:    report.SystemShare,
	}
}

// contextCostFrame restates run.Result.ContextCost in the frame's own types, on the same terms as
// contextFilesFrame: mechanical, and here rather than in internal/eventjson because that package
// must not reach into internal/run to compose a frame. A report with no rows composes a null
// `rows` member — the zero report the never-started exits carry, not an empty list.
func contextCostFrame(report domain.ContextCost) eventjson.ContextCost {
	var rows []eventjson.ContextCostRow
	for _, row := range report.Rows {
		rows = append(rows, eventjson.ContextCostRow{Name: row.Name, Bytes: row.Bytes, Tokens: row.Tokens})
	}
	return eventjson.ContextCost{
		Rows:       rows,
		Bytes:      report.Bytes,
		Tokens:     report.Tokens,
		Calibrated: report.Calibrated,
	}
}

// usageFrame restates the Firing's own cumulative token accounting for the frame. It is written
// out field by field on purpose: the frame's key order is golden-pinned (ADR 0075 D4) and differs
// from domain.Usage's field order, so a struct conversion cannot land here. The priced Spend
// (money) rides beside the tokens: currency is the label the run was priced in (run.Result.Currency),
// stated only on a reading with a priced call behind it (eventjson.FrameCurrency).
func usageFrame(u run.Usage, currency string) eventjson.Usage {
	return eventjson.Usage{
		Calls:              u.Calls,
		PromptTokens:       u.PromptTokens,
		CompletionTokens:   u.CompletionTokens,
		TotalTokens:        u.TotalTokens,
		CachedPromptTokens: u.CachedPromptTokens,
		Cost:               eventjson.CostAmount(u.CostMicros),
		Currency:           eventjson.FrameCurrency(u, currency),
		UnpricedCalls:      u.UnpricedCalls,
	}
}

// subAgentFrames restates each finished sub-agent run's fill and spend for the frame, in the
// finish order the Result already carries. A Firing that delegated nothing composes nothing, so
// the member is null rather than an empty list.
func subAgentFrames(runs []run.SubAgentUsage, currency string) []eventjson.SubAgentUsage {
	var frames []eventjson.SubAgentUsage
	for _, r := range runs {
		frames = append(frames, eventjson.SubAgentUsage{
			Used:               r.Used,
			Limit:              r.Limit,
			Task:               r.Task,
			Name:               r.Name,
			Model:              r.Model,
			Calls:              r.Calls,
			PromptTokens:       r.PromptTokens,
			CompletionTokens:   r.CompletionTokens,
			TotalTokens:        r.TotalTokens,
			CachedPromptTokens: r.CachedPromptTokens,
			Cost:               eventjson.CostAmount(r.CostMicros),
			Currency:           eventjson.FrameCurrency(r.Usage, currency),
			UnpricedCalls:      r.UnpricedCalls,
		})
	}
	return frames
}

// runHeadlessBody is the command's body: resolve the prompt and the bindings, compose the Config the
// runner is handed, run it once, and route what came back — the answer to stdout, everything else
// to stderr. It is split out of RunE so the whole path is one testable function.
//
// The Firing itself is not raised here: it goes through raise (wire_firing.go), the one act every
// unattended run is — the Reaction Runner, the record id, the composition, the offline gate and the
// run — because a headless run and a Firing are the same thing reached by different Drivers (ADR
// 0031). What stays in this function is only what this Driver decides — the prompt, the mode gate,
// the confinement backend and its eligibility ruling, the sweeps, the notices this command prints
// in its own voice, the store the record lands in, and the exit code each outcome maps to.
//
// lines is the Event-line stream when the caller asked for one and nil under `--format text`, which
// is the whole of what this function does differently for the two formats: it stamps the session id
// on the stream once the run has one, writes the opening frame at the moment the run is committed
// to, and withholds the plain-text answer from stdout that the frame will carry. The CLOSING frame
// is never written here — runHeadless above owns it, on every path out of this function.
//
// It returns the Result beside the error because that funnel needs both: a refusal that never
// started a run still carries what the session had already loaded, and the frame reports it.
func runHeadlessBody(
	cmd *cobra.Command,
	args []string,
	opts *config.Options,
	noSave bool,
	recipe string,
	lines *eventjson.Writer,
	deps headlessDeps,
) (run.Result, error) {
	// Every line this command narrates leaves through ONE lock from here on. The Reaction Runner built
	// below reports a Reaction's trouble on a Reaction worker's goroutine (internal/reactions), while
	// this function is still writing its own notices and its closing summary on the goroutine it was
	// called on — and Cobra's Print helpers hand both straight to the same io.Writer: a data race on
	// that writer (`go test -race`), and interleaved bytes on a real terminal. Wrapping the command's
	// error stream serialises the two at the only thing they share, so the reporter stays a plain
	// func(string) that knows nothing about this Driver and every line reads exactly as it did.
	cmd.SetErr(&serialWriter{w: cmd.ErrOrStderr()})

	// Before anything is resolved or constructed: with no prompt there is no run to configure. A
	// recipe run is the exception — its argument is only the text the recipe's inputs bind from, so
	// an absent one is empty text rather than a missing prompt, and stdin is never read for it: a
	// required input left unbound is the launch's own refusal (run.Spec.Recipe).
	prompt, launch := "", (*domain.RecipeLaunch)(nil)
	if recipe != "" {
		launch = &domain.RecipeLaunch{SkillID: recipe}
		if len(args) > 0 {
			launch.Text = strings.TrimSpace(args[0])
		}
	} else {
		resolved, err := resolveHeadlessPrompt(args, cmd.InOrStdin())
		if err != nil {
			return run.Result{}, notStarted(err)
		}
		prompt = resolved
	}

	// The same resolution a session performs (flag > env > file > default), so a headless run
	// talks to the server, and runs with the Reactions, a session on this host would.
	offer, err := config.ApplyConfigOffer(opts, cmd.Flags().Changed, os.Getenv, os.ReadFile,
		func(msg string) { cmd.PrintErrln(msg) })
	if err != nil {
		return run.Result{}, notStarted(err)
	}
	if err := refuseNegativeBudget(*opts); err != nil {
		return run.Result{}, notStarted(err)
	}
	// This command's own BOTTOM layer is plan. ApplyConfig's is the interactive ladder's
	// ask-before — a mode that consults a human — so leaving it in place would make the bare
	// `apogee headless "..."` a refusal on any host that has not spelled a mode out. An explicit
	// --mode still wins (it is refused below, loudly, if it names a mode with nobody to ask), and
	// so does an APOGEE_MODE or a `mode:` naming plan or auto.
	if !cmd.Flags().Changed("mode") && opts.Mode == string(domain.ModeAskBefore) {
		opts.Mode = string(domain.ModePlan)
	}
	mode, err := domain.ParseMode(opts.Mode)
	if err != nil {
		return run.Result{}, notStarted(err)
	}
	// The refusal happens HERE, before a Confiner is built or a model is bound: run.Once's own
	// ErrMode is the library's backstop, and a CLI that let the composition run first would spend
	// the work only to report a decision it could have made from the flag alone.
	if mode != domain.ModePlan && mode != domain.ModeAuto {
		return run.Result{}, notStarted(fmt.Errorf(
			"apogee headless: --mode %s consults a human and an unattended run has none "+
				"(use --mode plan or --mode auto)", mode))
	}

	// The Driver host opens this run's process-scope facilities (driverhost.go): the session's state
	// roots with the Project root the config source names, the stale-scratch sweep — the only beat
	// on which a host that is only ever driven headlessly reclaims the dirs earlier runs left
	// behind, since it never passes the TUI's boot — the confinement backend this host builds
	// through the dependency the host handed this command (headlessDeps), and the per-server stats
	// recorder (ADR 0085). The sweep is best-effort and silent: GC is never a reason a run fails to
	// start.
	//
	// Its teardown is deferred here: the recorder stops, and the Windows token backend puts the disk
	// back (ADR 0020 §2), saying the one sentence a teardown that could not owes on stderr. It is
	// deferred, which is why every failure below travels as a returned error: an os.Exit in this
	// function would leave the labels on the disk.
	//
	// The hard second interrupt (watchSecondInterrupt) is the one exit that does exactly that, and
	// leaves them there deliberately: the human asked for the process to stop, not for it to tidy
	// up first, and a label walk is exactly the tidying that would hold the shell for seconds. The
	// labels are not lost — a later session reverts them (winlabel.TeardownNotice's own remedy).
	host, err := openDriverHost(*opts, true, deps.confiner)
	if err != nil {
		return run.Result{}, notStarted(err)
	}
	defer func() {
		if notice := host.close(); notice != "" {
			cmd.PrintErrln(notice)
		}
	}()
	roots := host.roots

	// A reaction the Project config proposes runs nothing until it is adopted, and an unattended run
	// has nobody to ask, so it is skipped with one line naming it (ADR 0104 §12) — on stderr, where
	// it cannot contaminate the answer. The adopted ones are already in opts.Reactions and fire.
	if n := skippedReactionsNotice(roots.project, offer.Proposals); n != "" {
		cmd.PrintErrln(n)
	}

	// A plaintext `api-key:` and a retired `sub-agents: true` flag in the config file are worth
	// saying out loud here too (ADR 0047, ADR 0045), but only saying: the migration OFFERS are the
	// TUI's (prepareKeyMigration, prepareSubAgentsMigration), which a headless run never reaches
	// because it builds no rootWiring — and an unattended run has nobody to consent to an edit of the
	// human's own config (the ADR 0036 reasoning that keeps a headless start-up refusing rather than
	// picking). So no store is probed and nothing is written; the notices go to stderr, where they
	// cannot contaminate the answer. A file the flag scan stumbles on is silent rather than fatal,
	// exactly as it is for the offer, so its error is dropped — the plaintext notice survives it.
	notices, _ := configHygieneNotices(opts.Servers, filepath.Join(roots.config, "config.yaml"), neverPromptsHeadless)
	for _, notice := range notices {
		cmd.PrintErrln(notice)
	}

	// Auto's eligibility is ruled on HERE, by the surface that offered the mode (ADR 0033,
	// decision 3) — the same call the `/schedule` picker makes, through the same sentence, because
	// a Firing and a headless run are the same unattended thing reached by different Drivers.
	//
	// It cannot be left to the engine. agent.New refuses Auto only where it can see no filesystem
	// confinement AT ALL, whereas what breaks an unattended run is subtler: on a host that cannot
	// fence, an interactive Auto keeps working because every terminal command falls back to the
	// Approval path, and that is precisely the rung a headless run does not have. Its Approver
	// denies rather than asks (ADR 0033, decision 2), so auto there is a plan run wearing auto's
	// name that fails loudly at every write — after the model has been paid for the attempt. The
	// refusal happens before the Config is composed for that reason: nothing is sent, and exit 2
	// tells the script this is an invocation to fix rather than an outcome to read.
	if mode == domain.ModeAuto {
		posture := host.posture(mode, opts.ConfineToWorkspace)
		if blocked := probe.AutoUnattendedBlocked(
			"a headless run", posture.backend, posture.caps, opts.ConfineToWorkspace); blocked != "" {
			return run.Result{}, notStarted(fmt.Errorf(
				"apogee headless: --mode auto cannot run on this host — %s (use --mode plan, or "+
					"run unconfined with `confine-to-workspace: false` in ~/.apogee/config.yaml, "+
					"which is safe only on a disposable machine)", blocked))
		}
		// The other cell of the ladder: confinement switched OFF by the user's own explicit
		// acknowledgement. That is not blocked — a headless run is never held to a stricter bar
		// than a launch — but it is the one blanket loosen in the system, so it says so, in the
		// launch's own words and on stderr, where it cannot contaminate the answer.
		if posture.unconfined != "" {
			cmd.PrintErrln(posture.unconfined)
		}
		// The posture's degraded notice is deliberately NOT printed here, though runRoot prints it at
		// this point: its cell — auto, confinement asked for, a backend that cannot fence — is
		// exactly the cell refused two branches above, so the notice could never speak, and its
		// remedies (`/confine off`) are slash commands a headless run has no way to type. What the
		// TUI degrades to, this command refuses; the equivalence is pinned by a test rather than left
		// to the reader (headless_test.go, the degraded-cell test).
		//
		// The posture's residual disclosure IS printed, for the opposite reason: its cell is a
		// backend that fences — so the run is never refused — which knowingly leaves a write-class
		// access open (truncate(2) at landlock ABI 1–2; connect(2) AF_UNIX or mach-lookup, a
		// same-user service that can run commands outside the fence — ADR 0112). An unattended run
		// is exactly where that goes unnoticed otherwise, and it names no slash command. It is
		// disclosure on stderr, never a blocker: the answer on stdout is untouched.
		if posture.residual != "" {
			cmd.PrintErrln(posture.residual)
		}

		// Eager pre-warm of the confinement label walk, behind the SAME gate the launch path uses
		// (announceConfinement, wire_boot.go), which the posture answers — one gate function, never
		// a second copy, because a second copy is how the two boot paths drift apart. On the Windows
		// token backend a confined command labels the workspace tree at ~1 ms/object, and an
		// unattended run is exactly where a first command stalling on a large .git goes unexplained;
		// under Auto+confine a confined command is effectively certain, so the walk is hoisted here.
		// Off Windows PrewarmLabelWalk is an empty no-op (internal/platform/prewarm_other.go), so
		// this changes no byte of this command's output on any other host.
		//
		// The one deliberate difference from the launch path: the progress notice goes to the
		// command's own stderr writer rather than raw os.Stderr, because everything this command
		// narrates travels through the cobra writers.
		if posture.prewarm {
			host.prewarm(roots.workspace, cmd.ErrOrStderr())
		}
	}

	// The shared sessions store, opened by the Driver host whatever --no-save says: its two boot
	// sweeps are about the records ALREADY on disk, not about the one this run may add, so the flag
	// must not switch them off. Opening it costs nothing on its own — the store is a directory path
	// and a clock until something reads or writes.
	//
	// With `sessions.share-group:` set it writes every session file for that group, and the warning
	// a group-readable config.yaml owes goes to this command's stderr.
	//
	// The sweeps run here for the reason the daemon runs them: a host that only ever runs
	// `apogee headless` never passes the TUI's boot, so this is the only beat on which its retention
	// policy is applied and the undo stores its earlier runs left behind (a headless run opens a
	// snapshot store per record — internal/run) are reclaimed. That host is exactly the one most
	// likely to pass --no-save, which is why the sweeps run over the always-open store rather than
	// the record-writing one: --no-save promises no RECORD of this run, never an unswept store. No
	// id is kept — a headless run resumes nothing, and the record it is about to mint, and its own
	// snapshot store, do not exist yet.
	sessions, err := host.openStore(func(n tui.Notice) { cmd.PrintErrln(n.Text) }, nil)
	if err != nil {
		return run.Result{}, notStarted(err)
	}

	// The store the record lands in: the shared sessions store, so a headless run is browsable in
	// /sessions beside the conversations it ran beside. --no-save leaves it nil, which is
	// internal/run's own "persist nothing" and leaves Result.SessionID empty.
	var store *session.Store
	if !noSave {
		store = sessions
	}

	// Ctrl-C and SIGTERM end the run rather than the process: the cancellation flows out of Once
	// as a run failure carrying whatever the run had reached, so an interrupted run still prints
	// its partial answer and still saves its record.
	//
	// Installed BEFORE raise rather than between its gate and its run, so the composition's one
	// beat of the server is taken under the same ctx the run is: a Ctrl-C during that beat refuses
	// the Firing — the offline gate's own sentence, exit 2, a closing frame — instead of the process
	// dying by signal with nothing said. Deliberately one ctx and not two.
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// The second press, under `--format json` alone: the escape hatch a stream consumer needs when
	// the polite stop above is taking longer than the human is willing to wait
	// ([watchSecondInterrupt] carries the reasoning). The channel is buffered for the two presses
	// it counts, because signal.Notify drops what a full channel cannot take; the registration and
	// the watch both end with this function, so a run nobody interrupts leaves nothing behind.
	if lines != nil {
		sigs := make(chan os.Signal, 2)
		defer interruptSignals(sigs)()
		done := make(chan struct{})
		defer close(done)
		go watchSecondInterrupt(sigs, done, cmd.ErrOrStderr())
	}

	// The live view of the run, installed by raise on the sink the Config already carries — the
	// Reaction Runner since ADR 0073 — once the Firing is committed to. Everything a headless run
	// REPORTS comes back on Result, but a tool call, a delegation's start and a prune all happen
	// MID-run and leave no trace on the answer, so a human watching an unattended run would otherwise
	// see nothing at all for ten minutes and read it as hung (narrationSink). The sink WRAPS the
	// Runner rather than replacing it, exactly as run.Once's own tap wraps this one in turn
	// (run.Spec). The order that leaves is narration → Reactions → nothing: the renderer sees every
	// Event first, and installing Reactions cannot change what this command prints. It is a pointer
	// because it remembers each sub_agent call for its phase lines.
	//
	// Under `--format json` the encoder goes on TOP of that and never inside it, so the whole chain
	// reads engine → serialEventSink → eventTap → encoder → narration → Reactions. Outermost is the
	// only place it can correctly sit: writing an Event line is lossless and therefore BLOCKING (ADR
	// 0075 decision 9), while a reactions.Runner's Report callback is documented must-not-block
	// (internal/reactions), so an encoder installed inside the Runner would put a blocking stdout
	// write on the one path that promises not to block — and a reader that stopped reading would stall
	// the Reactions. Outermost also makes the stream complete: it sees every Event before any wrapper
	// below it can decide to render, swallow or fail on one.
	//
	// The narration goes quiet in the same breath, for the reason on the type: the prune, the
	// calls and the phases are already their own lines on stdout under json, and each stderr
	// sentence would be the same fact told twice.
	//
	// The opening frame is written HERE and not a line earlier: raise calls this decorator only once
	// its two gates have passed, and a `run_started` ahead of those refusals would announce a run that
	// never happened. What it states is what the run was asked to BE — the bindings and the posture it
	// was composed with — before it has done anything at all. The model is the one the composer
	// actually bound (a per-model rebind may have moved it off the entry's own `model:`), and the
	// version is the full build string `apogee --version` prints, so a consumer can tell which
	// binary produced a stream it is reading back later.
	entry := opts.StartupEntry
	narrate := func(recordID string, cfg apogee.Config, sink domain.EventSink) domain.EventSink {
		var events domain.EventSink = &narrationSink{inner: sink, out: cmd.ErrOrStderr(), quiet: lines != nil}
		if lines == nil {
			return events
		}
		events = lines.Wrap(events)
		// The Writer was built before ApplyConfig resolved the `currency:` label, so the label
		// reaches it here — before the first usage line, and from the same opts the run's Spec
		// prices its record in (run.Spec.Currency).
		lines.SetCurrency(opts.Currency)
		lines.RunStarted(eventjson.RunStarted{
			Session:   recordID,
			Workspace: roots.workspace,
			Model:     cfg.Model,
			Server:    entry.Name,
			Mode:      string(mode),
			Bypass:    opts.Bypass,
			Confined:  opts.ConfineToWorkspace,
			Version:   apogee.Version(),
		})
		return events
	}

	// The stream's identity, stamped the moment the run acquires one — raise mints the id and hands it
	// here before it composes anything, so every line written from here on carries it and every line
	// before it carries null: a refusal that happened before the id existed reports honestly that the
	// run had none, rather than being back-dated into one, and a refusal AFTER it (a Config that would
	// not compose, a server that answered nothing) still names the session on its closing frame. The
	// source is raise's own id and never run.Result.SessionID, which --no-save leaves empty on a run
	// that had an id all along (ADR 0075 decision 5).
	onID := func(recordID string) {
		if lines != nil {
			lines.SetSession(recordID)
		}
	}

	// A Reaction's trouble is reported on stderr, beside every other thing this command narrates:
	// stdout is the model's answer and nothing else, and a Reaction that failed is a fact about a
	// script the user configured rather than anything the answer should carry. The same function
	// serves both lanes (firingInputs.report), so one `reactions:` file's trouble reads the same way
	// whichever lane it came from.
	reportReaction := func(line string) { cmd.PrintErrln(line) }

	// The skill catalog this run resolves through, built here rather than left to raise's default so
	// the SAME catalog both serves the run and reports what it could not load. A SKILL.md that failed
	// to load is otherwise silent in an unattended run — a `/name` in the prompt would stay prose
	// with nothing to say why — so its report goes to stderr before the model is asked anything, in
	// the wording the TUI's /skills report uses (skills.FailedLines). Only failures are reported: a
	// shadowed skill is a working one, and saying so stays the /skills report's job. Escape-stripped
	// because the names, reasons and paths trace to files the repo authored.
	skillCatalog := firingSkillProvider(*opts, roots)
	for _, line := range skills.FailedLines(skillCatalog.Skipped()) {
		cmd.PrintErrln(sanitize.StripEscapes(line))
	}

	// The one act every unattended run is (raise, wire_firing.go), reached from this Driver's own
	// inputs: the startup selection as the bound entry, this invocation's roots and mode, the skill
	// catalog built above, and no key resolver or width source of its own — a command that runs once
	// has no longer-lived facility to share, so the composer's own defaults are exactly right there.
	// No Schedule: a headless run belongs to none, so its Reactions stamp none onto their payloads.
	//
	// What comes back beside the Result is the per-model rebind's narration: a built-in Model
	// profile announcing itself, and the roster delta such a profile carries. It goes to stderr,
	// where it cannot contaminate the answer, and it is printed BEFORE the error is read: a refusal
	// still had a composition behind it, and what that composition said stands whether or not the
	// run went on.
	//
	// The interrupt-aware ctx above is the ONE ctx the composition and the run share, which is what
	// makes a Ctrl-C during the composition's beat land as a refusal — the offline gate's own sentence
	// ("… context canceled"), exit 2, the closing frame written — rather than a process dying by
	// signal with nothing said.
	res, notices, runErr := raise(ctx, firingInputs{
		opts:     *opts,
		entry:    entry,
		roots:    roots,
		confiner: host.confiner,
		mode:     mode,
		recipe:   launch,
		skills:   skillCatalog,
		report:   reportReaction,
		// The user's run budgets and the one continuation of a cut-off reply ride on this Driver's own
		// runner, never on raise (headlessRunner).
		runner: headlessRunner(deps.runner, run.Budget{
			MaxTurns:    opts.HeadlessMaxTurns,
			MaxWallTime: opts.HeadlessMaxWallTime,
		}),
		// The Driver host's per-server stats recorder (ADR 0085): every upstream attempt this run
		// makes is appended to the home's server-stats.jsonl while `server-stats:` is on. Off, it
		// opens nothing, so the file is neither read nor written.
		stats: host.stats,
	}, prompt, nil, store, onID, narrate)
	for _, n := range notices {
		cmd.PrintErrln(n)
	}

	// A refusal that stopped the Firing before it was raised is exit 2, not exit 1: the composition
	// would not produce a Config, or the bound server answered NOTHING — Beat.State.Answered false
	// only for a transport-level failure, never for a 401, a 404 or a 429, which are answers this
	// Driver cannot judge (raise carries the gate's whole reasoning). Nothing was sent, no session record was
	// written and no token was spent, so what a script must do about it is fix the invocation, not
	// read an outcome. The sentence is the composer's own, verbatim (errNotStarted), and for the gate
	// it is notice.ServerOffline — the one composer all three Drivers read, so a human who has seen a
	// session refuse a send reads the same sentence from an unattended run.
	var refused errNotStarted
	if errors.As(runErr, &refused) {
		return run.Result{}, notStarted(runErr)
	}

	// What the workspace context files contributed, one line apiece on stderr: the same three
	// sentences a session shows in its transcript, composed once in internal/notice so the two
	// Drivers narrate one event with one wording. ALL of them print, anomaly or not — an
	// unattended run has no transcript to scroll back through, so the plain record of what loaded
	// is worth as much here as the loud skips are.
	//
	// It sits ABOVE the never-started exit below deliberately: a Firing refused before submit has
	// still LOADED its context files (run.Once populates the report on that exit), and reporting
	// them is the whole point of carrying them out of a run that produced no answer.
	//
	// Escape-stripped exactly as the answer is below: the names trace to config and the errors to
	// the filesystem, and internal/notice composes without sanitising by contract.
	for _, n := range notice.ContextFileNotices(res.ContextFiles) {
		cmd.PrintErrln(sanitize.StripEscapes(n.Text))
	}

	// A refusal that stopped the Firing before it began is exit 2, not exit 1 — nothing was sent
	// and nothing was saved, so what a script must do about it is fix the invocation, not read an
	// outcome. run.Once marks that class structurally rather than by sentinel: it returns ZERO
	// TURNS from each of its three pre-run exits (a mode a Firing may not run, an Agent that would
	// not construct, a prompt it would not accept) and at least one Turn from every run it actually
	// drove. Turns is the field this gate reads, and it is the only one that stays zero: a pre-run
	// exit may still carry a populated Result — the prompt-refusal one reports the context files
	// the session had already loaded. So a non-nil error with no Turn behind it is a run that never
	// started, whatever it travelled out of: Auto on a host with no filesystem confinement, an
	// endpoint no config ever set, a model that would not bind.
	//
	// It returns here, ahead of the answer and the summary: there is no answer, and a "turns: 0"
	// line would report a run that never happened. friendlyConstructErr names the rungs still open
	// for the Auto case and passes every other refusal through untouched.
	if runErr != nil && res.Turns == 0 {
		return res, notStarted(friendlyConstructErr(runErr))
	}

	// The product, first and alone on stdout — before the summary, before any error — so a
	// pipeline reads the model's text and nothing else, and so a run whose RECORD failed to save
	// still hands over the answer it produced.
	//
	// Escape-stripped on the way out (internal/sanitize, which owns the set and the reasons):
	// Result.FinalText is RAW model output by contract (internal/run: the answer crosses as plain
	// data, ADR 0010), and stdout is a terminal often enough that the strip belongs at this render
	// seam, exactly as the TUI strips at its own.
	//
	// Written through OutOrStdout rather than cmd.Println: Cobra's whole Print/Printf/Println
	// family resolves to OutOrStderr, so it would put the answer on STDERR in every real
	// invocation (the fallback only differs when a caller has wired an out writer, which is
	// tests and nothing else). The product goes to real stdout; notices and the summary below
	// travel by PrintErrln, which does target the err stream.
	//
	// It is skipped entirely under `--format json`: there stdout IS the Event lines and nothing
	// else (ADR 0075 decision 6), the answer already rides them twice over — every `message` line
	// and the closing frame's `final_text` — and a raw line printed into the middle of a JSONL
	// stream would break every consumer of it.
	if lines == nil {
		if text := sanitize.StripEscapes(res.FinalText); text != "" {
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), text)
		}
	}
	// What the run CHANGED on disk, ahead of the readings: a header naming the count and one
	// indented path per entry (writtenFilesLines composes; the daemon logs the same block). A run
	// that recorded no write prints nothing at all — silence is the honest report, and a "0 files"
	// header on every read-only run would be noise on the Driver whose whole output is grepped.
	//
	// It sits below the answer and above the fill lines because it is the run's OUTCOME rather than
	// its narration: a human reading an unattended Auto run wants what moved in the workspace
	// before what the window cost. Faulted and failed runs reach here too, and those are exactly
	// the runs whose half-finished writes have to be visible.
	//
	// stderr, like every other narration on this Driver: the stdout contract is the answer alone
	// (TestHeadlessAnswerLandsOnTheProcessStdout), so no part of this block may take OutOrStdout.
	for _, line := range writtenFilesLines(res.Wrote) {
		cmd.PrintErrln(line)
	}
	// And the command that puts those changes back, when this run left a journal that outlives it:
	// the report is only half an account if the human who reads it has no way to act on it.
	if line := undoVerbLine(res); line != "" {
		cmd.PrintErrln(line)
	}
	// Each delegated run's own context fill, one line apiece and ahead of the summary: the summary
	// speaks for the Firing as a whole, and a sub-agent fills a window of its OWN, which no
	// top-level figure stands in for. A run that delegated nothing prints none of these lines.
	for _, line := range headlessSubAgentLines(res.SubAgents) {
		cmd.PrintErrln(line)
	}
	// What the run SPENT, beside what it filled: the fill lines above say how full each window
	// ended, these say how many tokens got it there — the Firing's own totals first, then one
	// line per delegated run that accounted for anything. A run whose Upstream reported no usage
	// prints none of them.
	for _, line := range headlessUsageLines(res) {
		cmd.PrintErrln(line)
	}
	// What apogee itself put in front of the model at Turn 1 (ADR 0079): the estimate over the
	// standing content and the tool menu, and the server's own Turn-1 count once one landed. A run
	// that constructed no Agent has no rows and prints no line.
	if line := headlessContextCostLine(res); line != "" {
		cmd.PrintErrln(line)
	}
	cmd.PrintErrln(headlessSummary(res))

	if runErr != nil {
		// A failed run still reports what it salvaged: run.Once saves whatever completed before
		// it stopped, and naming that record is what lets a human open the interrupted run rather
		// than guess at it (partialRunSuffix, the wording every Driver's failure carries).
		if res.SessionID != "" {
			return res, runFailed(fmt.Errorf("%w %s", runErr, partialRunSuffix(res.SessionID)))
		}
		return res, runFailed(runErr)
	}
	// A recipe whose workflow did not end in usable work is a run that failed, though the Firing
	// itself went on to its answer: the answer speaks over result lines that record the stop, the
	// failure or a blocked receipt on every item, and a script reading only the exit status would
	// otherwise take that for a completed run. Like the failure above it outranks a fault.
	// The judgement is the one the daemon's scheduled recipe firings share (recipeWorkflowFailure,
	// wire_firing.go); this Driver only says whose failure it is.
	if err := recipeWorkflowFailure(launch, res.Workflow); err != nil {
		err = fmt.Errorf("apogee headless: %w", err)
		if res.SessionID != "" {
			err = fmt.Errorf("%w %s", err, partialRunSuffix(res.SessionID))
		}
		return res, runFailed(err)
	}
	// An abandoned final Turn is exit 3, and it is decided AFTER the failure branch above on
	// purpose: a run that errored is exit 1 whether or not it also faulted, because the error is
	// the more actionable of the two. What reaches here is a run that returned no error and still
	// has no answer — the answer text above is the run's last words, so the error names the fault
	// the engine reported (run.Result.Fault) and, like a failure, the record it can be read in.
	if res.Faulted {
		err := fmt.Errorf("apogee headless: the run's final turn was abandoned — %s", res.Fault)
		if res.SessionID != "" {
			err = fmt.Errorf("%w %s", err, partialRunSuffix(res.SessionID))
		}
		return res, exitError{code: exitRunFaulted, err: err}
	}
	// A budget stop is exit 4, decided AFTER the fault branch: a run whose final Turn was abandoned
	// exits 3 whatever budget it also reached, because the fault says the run's last words are not
	// an answer, which a script must hear first. What reaches here is a run that kept every Turn it
	// finished and was stopped at the boundary a user-set budget fell on. The error is the one
	// stderr line main prints, so it is not also printed here; like a fault it names the record.
	if stop := res.BudgetStop; stop != nil {
		err := fmt.Errorf("apogee: run stopped at its %s budget (%s)", stop.Budget, stop.Limit)
		if res.SessionID != "" {
			err = fmt.Errorf("%w %s", err, partialRunSuffix(res.SessionID))
		}
		return res, exitError{code: exitBudgetStop, err: err}
	}
	return res, nil
}

// headlessRunner returns the runner this Driver hands raise, with what only a headless run asks for
// set on the Spec on the way through: the user's run budget, and the one continuation of a final
// reply cut off at its output cap (run.Spec.ContinueCutOff; ADR 0046, amendment of 2026-12-19). Both
// are set HERE, in headless's own runner, and never in the Options resolution or in raise: raise
// builds run.Spec for every Driver, and the TUI, the daemon and the runs /schedule raises are never
// bounded by these keys, whatever the file or the environment says (docs/manual/configuration.md,
// Headless run budgets), nor do they continue a reply by themselves.
//
// A nil next is run.Once, as it is for raise. next is called after the Spec is completed, so a test
// that wraps run.Once to inject a clock sees the Spec a production run would.
func headlessRunner(
	next func(context.Context, run.Spec) (run.Result, error),
	budget run.Budget,
) func(context.Context, run.Spec) (run.Result, error) {
	if next == nil {
		next = run.Once
	}
	return func(ctx context.Context, spec run.Spec) (run.Result, error) {
		spec.Budget = budget
		spec.ContinueCutOff = true
		return next(ctx, spec)
	}
}

// serialWriter guards one io.Writer with a mutex, so goroutines that narrate at the same time can
// neither race on it nor split each other's lines. One Write is one line here: Cobra's Print
// helpers format the whole line before they write it, so the lock is never taken mid-line.
type serialWriter struct {
	mu sync.Mutex
	w  io.Writer
}

// Write hands p to the wrapped writer with the lock held.
func (s *serialWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

// resolveHeadlessPrompt reads the run's single prompt: the positional argument when there is one,
// else all of stdin, up to maxHeadlessPromptBytes — past it the prompt is refused whole, never
// truncated. The result is trimmed — a heredoc's trailing newline is not part of what the user
// asked — and an empty result is a usage error rather than an empty request to the model.
func resolveHeadlessPrompt(args []string, stdin io.Reader) (string, error) {
	raw := ""
	if len(args) > 0 {
		raw = args[0]
	} else {
		data, err := boundedio.ReadAll(stdin, maxHeadlessPromptBytes)
		if errors.Is(err, boundedio.ErrTooLarge) {
			return "", errHeadlessPromptTooLarge
		}
		if err != nil {
			return "", fmt.Errorf("apogee headless: read the prompt from stdin: %w", err)
		}
		raw = string(data)
	}
	prompt := strings.TrimSpace(raw)
	if prompt == "" {
		return "", errHeadlessNoPrompt
	}
	return prompt, nil
}

// headlessSummary is the one line a headless run says about itself, on stderr beside the answer:
// where the record landed, how many Turns it took, and how many gated actions the fail-safe
// denier refused. The denial count is reported rather than promoted to an exit code — a plan run
// that reached for a write did its job and said so — and the record segment is omitted when there
// is no record, which is both --no-save and a save that failed.
func headlessSummary(res run.Result) string {
	stats := fmt.Sprintf("turns: %d · denied: %d", res.Turns, res.Denied)
	if res.Faulted {
		// The one line a script greps has to say the run has no answer, not only the exit code:
		// a pipeline that keeps the summary and drops the status would otherwise read a faulted
		// run as a completed one.
		stats += " · faulted"
	}
	if res.CutOff {
		// The text on stdout stops short of its end: on a faulted run the continuation did not complete
		// it (cut off too, or failed for another reason, which Fault names), and on one a budget left
		// no room to continue it is the only sign a text-mode caller gets.
		stats += " · cut off"
	}
	if res.SessionID == "" {
		return stats
	}
	return "session: " + res.SessionID + " · " + stats
}

// skippedReactionsNotice is the one line an unattended run says about the reactions the Project
// config of projectRoot proposes that nobody on this machine has adopted (ADR 0104 §12): it fires
// none of them, and an unattended run has nobody to ask, so it names them and the command that
// answers them. It is the shared composer behind both unattended Drivers — runHeadlessBody prints it
// on stderr, daemonWiring.firingOptions logs it once per Project root — and it is composed from
// the offer the layered load returned there (config.ProjectOffer), never by the loader, so a
// session and `apogee project adopt`, which ask, say nothing of it. An adopted or rejected
// reaction, a proposed Allow rule and a proposed server earn no line: the first fires, the second
// was answered, and the others never fire on their own.
// Nothing proposed composes "".
func skippedReactionsNotice(projectRoot string, proposals config.ProjectProposals) string {
	var names []string
	for _, p := range proposals.Proposed {
		if p.Kind == apogee.ProposalReaction {
			names = append(names, tui.AdoptionEntryName(p))
		}
	}
	if len(names) == 0 {
		return ""
	}
	pronoun := "it is"
	if len(names) > 1 {
		pronoun = "they are"
	}
	return fmt.Sprintf("apogee: project config %s proposes %s; this run skips %s until %s adopted "+
		"— answer with `apogee project adopt` in that project",
		config.ProjectFilePath(projectRoot), strings.Join(names, ", "), objectPronoun(len(names)), pronoun)
}

// objectPronoun is "it" for one and "them" for more.
func objectPronoun(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
}

// writtenFilesLines renders what a Firing CHANGED on disk: a header naming the count, then one
// indented path per entry, in the order the run first wrote each. It is the shared composer behind
// both unattended Drivers — runHeadless prints the block on stderr, daemonWiring.fire logs it — so
// the two narrate one event in one wording, and a run that recorded no write composes nothing at
// all (a nil slice, not an empty header).
//
// The header says "changed", not "wrote", because the list is exactly run.Result.Wrote: the write
// funnel journals a delete_file target and a move_file SOURCE as well as a creation, so paths the
// run REMOVED ride in it and a "wrote —" header over them would be a lie.
//
// Paths only, and no verb column: the TUI's undo lines (internal/tui/undo.go) describe UNDOING a
// change — a created file reads `delete`, a modified one `restore`, and a file touched since reads
// `skip` — which is the opposite account of the one this block gives. These lines say what
// happened; the revert both Drivers can offer is its own line beneath them (undoVerbLine).
//
// Escape-stripped to a single line apiece: a path traces to a model-chosen tool argument, and both
// sinks are one-line-per-entry — the daemon log by contract (daemon.go), a stderr list by shape.
func writtenFilesLines(paths []string) []string {
	if len(paths) == 0 {
		return nil
	}
	lines := make([]string, 0, 1+len(paths))
	lines = append(lines, "changed — "+strconv.Itoa(len(paths))+" file(s) this run:")
	for _, path := range paths {
		lines = append(lines, "  "+sanitize.StripEscapesToLine(path))
	}
	return lines
}

// undoVerbLine offers the revert this Firing's writes can still have: the exact
// `apogee undo <session-id>` command, indented under the written-files block both unattended
// Drivers print above it. It is the other half of ADR 0074's persistence — the journal now outlives
// the process that wrote it, so a human reading a report after the fact has somewhere to go — and
// it is composed once here for the same reason the block above it is: the daemon's log and the
// headless stderr must name one command, not two spellings of it.
//
// The command it names, and the gate that decides whether there is one, are undoCommand's — this
// line is that command dressed for a report, escape-stripped to one line because the id is the
// record's own and both sinks are one-line-per-entry.
func undoVerbLine(res run.Result) string {
	command := undoCommand(res)
	if command == "" {
		return ""
	}
	return "  undo with: " + sanitize.StripEscapesToLine(command)
}

// undoCommand is the exact `apogee undo <session-id>` that reverts this Firing's writes, or empty
// when there is no revert to offer. It is the ONE gate behind every offer of the verb — the line
// both unattended Drivers print (undoVerbLine) and the Outcome every Firing reports
// (firingOutcome, wire_firing.go) — so a surface never names a command the report would not.
//
// Three conditions, all of them necessary. There is a change to revert (the run wrote something),
// a record to name (an unsaved run opens no store), and run.Result.UndoNote is
// EMPTY — the note is why the journal was the in-memory funnel one, whose records this process
// alone ever held, so offering a verb against it would send a human to a command that answers
// "nothing to undo". Any one of the three missing composes nothing at all.
//
// RAW: the id crosses as the record carries it, and each surface strips at its own render seam.
func undoCommand(res run.Result) string {
	if len(res.Wrote) == 0 || res.SessionID == "" || res.UndoNote != "" {
		return ""
	}
	return "apogee undo " + res.SessionID
}

// headlessSubAgentLines renders what each delegated run did to its own context: one line per
// finished sub-agent run, in the order the runs finished, stating how full that run's window got
// and which delegation it was. It is the headless twin of the reading the TUI paints on a collapsed
// sub-agent block — the same fill, from the same events, on the Driver that has no block to paint.
//
// A run whose reading or whose window is zero is omitted rather than spelled against nothing (the
// TUI cell's rule, and the gauge's before it): a fill only means something beside its limit.
//
// A run that went to a DIFFERENT model than the session's — a delegation routed to the Sub-agent
// server (ADR 0045) — closes the line with that model. It is the first thing a reader needs when a
// delegation behaves unlike the session that asked for it, and it is silent otherwise: routing off,
// or a target bound to the same model, prints exactly the line this Driver always printed. The
// field is already the answer to "does it differ" (run.SubAgentUsage.Model), so nothing here holds
// the session's model to compare against; what happens here is the escape strip every wire-sourced
// cell on this line gets, a server-reported id being no more trusted than a model-written name.
func headlessSubAgentLines(runs []run.SubAgentUsage) []string {
	lines := make([]string, 0, len(runs))
	for _, r := range runs {
		if r.Used <= 0 || r.Limit <= 0 {
			continue
		}
		line := "sub-agent: " + format.Tokens(r.Used) + "/" + format.Tokens(r.Limit)
		if who := headlessSubAgentTarget(r); who != "" {
			line += " · " + who
		}
		if model := clipSubAgentTask(sanitize.StripEscapesToLine(r.Model)); model != "" {
			line += " · " + model
		}
		lines = append(lines, line)
	}
	return lines
}

// headlessUsageLines renders what the run SPENT: the Firing's own cumulative totals on one line,
// then one line per delegated run that accounted for anything, in the order the runs finished. It
// is the headless twin of the /usage popup — the same per-agent totals, from the same events, on
// the Driver that has no popup to open — and it deliberately does NOT print a session total: the
// lines are the addends, and a script that wants the sum can take it without this parser inventing
// a row for it.
//
// A grain that counted no call is omitted rather than printed as four zeros, which is the fill
// lines' self-hiding rule applied to the reading this one carries: an Upstream that reports no
// usage leaves a run with nothing to say, not with a spend of zero. Sub-agent lines are named by
// headlessSubAgentTarget, so a child is named here exactly as it is named a few lines above.
func headlessUsageLines(res run.Result) []string {
	lines := make([]string, 0, 1+len(res.SubAgents))
	if line := headlessUsageLine(res.Usage, res.Currency, ""); line != "" {
		lines = append(lines, line)
	}
	for _, r := range res.SubAgents {
		if line := headlessUsageLine(r.Usage, res.Currency, headlessSubAgentTarget(r)); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// headlessUsageLine spells one agent's cumulative totals, "" when that agent accounted for no
// call at all. The counts go through format.Tokens like every other reading the binary prints, so
// a spend reads in the same units as the fill beside it; who is the delegation label the line ends
// with, empty for the Firing's own totals, which need no label because they are the run's.
//
// The cached column is the one counter that hides itself: it is a SUBSET of the prompt count that
// most Upstreams never report, so a zero there means "this server said nothing about caching"
// rather than a spend of zero — the same self-hiding rule the fill lines apply, and the reason it
// is appended after the counters the line always carries rather than wedged between them.
//
// The priced Spend (money) hides itself on the same terms (ADR 0093): a reading with no priced
// call behind it carries no amount, so no `spend` column appears for it; one with a priced call
// appends the amount in currency (domain.FormatCost), led by "≥ " when some of its calls were
// unpriced, because then the amount covers only part of what the agent spent.
func headlessUsageLine(u run.Usage, currency, who string) string {
	if u.Calls <= 0 {
		return ""
	}
	line := fmt.Sprintf("usage: calls %d · prompt %s · completion %s · total %s",
		u.Calls, headlessTokens(u.PromptTokens), headlessTokens(u.CompletionTokens), headlessTokens(u.TotalTokens))
	if u.CachedPromptTokens > 0 {
		line += " · cached " + headlessTokens(u.CachedPromptTokens)
	}
	if spend := headlessSpend(u, currency); spend != "" {
		line += " · spend " + spend
	}
	if who != "" {
		line += " · " + who
	}
	return line
}

// headlessSpendPartialMark leads an amount that covers only some of the calls behind it — the rest
// ran on a server with no `price:` — the /usage pane's own mark for the same reading.
const headlessSpendPartialMark = "≥ "

// headlessSpend spells one reading's priced amount with its currency label, "" when no call behind
// it was priced.
func headlessSpend(u run.Usage, currency string) string {
	if u.PricedCalls <= 0 {
		return ""
	}
	amount := domain.FormatCost(u.CostMicros, currency)
	if u.UnpricedCalls > 0 {
		return headlessSpendPartialMark + amount
	}
	return amount
}

// headlessContextCostLine spells the Turn-1 context cost — what apogee itself put in front of the
// model before the user's prompt — as one line, "" when the run has no report to spell (a
// stubbed or never-constructed run carries no rows), which is the usage line's own self-hiding
// rule. Unmeasured, it is the estimate with its per-piece breakdown, and the parenthesis lists
// only the rows the report carries (a prompt-less run has no `prompt` column):
//
//	context cost: ~812 tokens (prompt 640 · orientation 90 · tool menu 82)
//
// Once the server's own Turn-1 count has landed (run.Result.Turn1Usage) the measured figure leads
// and the estimate follows it, so a script that greps the line always finds the better number
// first:
//
//	context cost: 1234 tokens measured at turn 1 (estimate ~812)
//
// The counts are printed in full rather than through format.Tokens: this line exists to be
// charted, and a coarse "1k" beside an estimate of "~812" would hide exactly the difference it
// is there to show.
func headlessContextCostLine(res run.Result) string {
	cost := res.ContextCost
	if len(cost.Rows) == 0 {
		return ""
	}
	if res.Turn1Usage.PromptTokens > 0 {
		return fmt.Sprintf("context cost: %d tokens measured at turn 1 (estimate ~%d)",
			res.Turn1Usage.PromptTokens, cost.Tokens)
	}
	pieces := make([]string, 0, len(cost.Rows))
	for _, row := range cost.Rows {
		pieces = append(pieces, fmt.Sprintf("%s %d", row.Name, row.Tokens))
	}
	return fmt.Sprintf("context cost: ~%d tokens (%s)", cost.Tokens, strings.Join(pieces, " · "))
}

// headlessTokens is format.Tokens with a spelling for zero. The shared formatter renders a
// non-positive count as the EMPTY string, because everywhere else in the binary a zero reading is
// one to hide; on a usage line the counter is a labelled column that the line has already earned by
// counting a call, so an absent number would leave "total ·" hanging rather than say what it means.
// A server that reports the two parts and omits the sum is exactly that case (run.Usage.TotalTokens).
func headlessTokens(n int) string {
	if text := format.Tokens(n); text != "" {
		return text
	}
	return "0"
}

// headlessSubAgentTarget says WHICH delegation a sub-agent line is reporting on: the short name the
// call gave it, falling back to the delegated task's first line when it gave none — which is every
// delegation written before the name argument existed, and every one a Reaction synthesises. The
// choice itself is title.DelegateLabel, the one rule every Driver's delegation display asks; this
// Driver has no run header to paint, and still names a child exactly as the one that does.
//
// What is this seam's own is the treatment both spellings get before the rule sees them, because
// run.SubAgentUsage hands both over as raw model output on the same terms as the answer: stripped of
// control characters HERE, at this render seam, in the line-safe form — so neither can rewind or
// re-column the reading it sits beside — and clipped afterwards, so a model that "named" a
// delegation with a screenful of instructions cannot take the terminal over with one line. Passing
// the STRIPPED spellings in is what decides the fallback on the rendered form: a name that is
// nothing but control characters leaves the task showing rather than blanking the slot.
func headlessSubAgentTarget(r run.SubAgentUsage) string {
	return clipSubAgentTask(title.DelegateLabel(
		sanitize.StripEscapesToLine(r.Name),
		sanitize.StripEscapesToLine(r.Task),
	))
}

// headlessTaskMax is how wide a delegated task prints on a sub-agent line, in runes: enough for a
// real instruction to be recognisable, little enough that the reading it follows stays the line's
// point. Runes rather than bytes, so the cap does not vary with the alphabet the task is in.
const headlessTaskMax = 80

// clipSubAgentTask cuts a task label to headlessTaskMax runes, ellipsis included in the cap, so a
// clipped label is never wider than an unclipped one. It never splits a rune: the cut is made on
// the decoded slice, not on the bytes. A delegation's name is spent from the same budget
// (headlessSubAgentTarget): it stands in the same slot, and a name is not licence to be wider. So
// is the live narration's summary and error text (narrationLine): one width for every label this
// Driver prints beside a tool or a delegation.
//
// The cut itself is sanitize.ClampRunes; what stays here is the one way this rule differs from the
// other clips: the ellipsis is spent from the cap rather than added past it, so the fit test runs
// at headlessTaskMax and only a longer label is clamped, to headlessTaskMax-1. A label of exactly
// headlessTaskMax runes therefore prints whole.
func clipSubAgentTask(task string) string {
	if utf8.RuneCountInString(task) <= headlessTaskMax {
		return task
	}
	return sanitize.ClampRunes(task, headlessTaskMax-1) + "…"
}
