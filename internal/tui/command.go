package tui

import (
	"fmt"
	"strings"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/refs"
)

// ----------------------------------------------------------------------------
// Chat input mini-language — the parse layer
// ----------------------------------------------------------------------------
//
// This file is the pure, Model-free parser between the input box and the agent: it
// classifies a raw input line into a local /command or an agent message, and extracts
// @file references from a message. apogee-code's webview (media/chat.js, array Ws) is the
// behavioral oracle. Keeping it a pure function of the input string makes it unit-testable
// without standing up a Model. The one reach toward the Model is the registry's run column,
// which NAMES each verb's method so the row says what the verb does; nothing here calls one.

// inputKind classifies a parsed input line.
type inputKind int

const (
	kindMessage      inputKind = iota // free text for the agent (with @file refs extracted)
	kindCommand                       // a recognised /command handled locally or as a canned turn
	kindUnknownSlash                  // the whole input is one /word naming nothing — refused, never sent
)

// parsedInput is the result of classifying one raw input line. For kindCommand, command
// names the recognised verb (without the leading slash); args carries the verb's argument tokens
// for every takesArgs verb (nil for the rest, which ignore what follows them, as they always
// have); rest carries the SAME arguments unsplit — the line's raw tail, for the one verb whose
// argument is prose rather than tokens (/schedule's prompt, which must reach the model spaced and
// lined as it was typed); verbArgs carries the dedicated argument parse of a verb that declares a
// grammar of its own — ONE opaque value rather than one typed field per such verb, produced by that
// verb's commandSpec.parseArgs hook and read back through [verbArgsOf], which answers the zero value
// of the type asked for on every line the hook did not run for (that zero value IS each grammar's
// bare form: a status report for /confine, a listing for /color-scheme, a preview for /undo, so no
// reader needs to test which verb it holds); and err is set when a
// recognised verb was given arguments it does not understand. An arguments error stays a
// kindCommand: the router reports the usage line rather than sending the line to the agent or
// silently doing nothing. For kindMessage, text is the line (trimmed, with @tokens and "/id"
// skill tokens left in place so the model sees what was referenced), fileRefs holds the extracted
// workspace-relative paths, skillIDs the extracted skill references, and skillSpans the byte
// ranges those references occupy IN text — one per occurrence, which is what a sent block paints
// its inline accent from ([skillSpan]). For kindUnknownSlash,
// text is the lone token as typed (leading slash included) — the refusal note names it back
// (unknownSlashNote) and nothing else on the value is set.
//
// recipe is set on a kindMessage only, and only by [parsedInput.withRecipe] after the parse: the id
// of the Recipe skill the line opens with ("/audit internal/"), which the engine RUNS as a
// Workflow rather than attaching its body (ADR 0087 D6). That id is taken out of skillIDs — its
// body is never attached — and travels as the launch the engine keys on instead
// ([parsedInput.userInput]).
//
// images is set on a kindMessage only, and only by [promptEditor.submitParse]: the pending images
// attached beside the box (ctrl+v, a pasted image path), which are not text and so no parse of the
// line can find. The idle send carries them ([parsedInput.userInput]); the staging paths build
// their own text-only input and leave them pending.
type parsedInput struct {
	kind       inputKind
	command    string
	args       []string
	rest       string
	verbArgs   any
	err        error
	text       string
	fileRefs   []string
	skillIDs   []string
	skillSpans []skillSpan
	recipe     string
	images     []domain.Image
}

// commandSpec is one verb of the "/" namespace: what the parser does with it and what the
// dropdown shows for it. name is the verb without its leading slash; summary is the one-line
// description the dropdown displays beside it. The seven flags say how the verb behaves:
//
//   - takesArgs — the verb reads what follows it, and parseInput hands it the tokens in
//     parsedInput.args. A verb whose grammar is richer than a token list declares that grammar on
//     the same row, as the parseArgs hook below, and gets its dedicated parse on top of the tokens;
//     every non-takesArgs verb ignores surplus tokens, as it always has. It is also what the
//     dropdown reads to COMPLETE such a verb rather than run it
//     (acceptAutocomplete), unless the row also carries runsBareAtAccept: firing a verb that is not
//     finished would be wrong.
//
//   - runsBareAtAccept — the verb takes arguments, but its BARE form is meaningful and safe to fire
//     from the completion menu: it mutates nothing on its own. /model, /server and /sub-agents-server
//     open a chooser and change nothing until the picker's own accept; /skills only reports its
//     catalog, its one writing form being spelled out ("/skills export <id>"). Accepting such a row RUNS it — the same answer
//     /settings' row gives — instead of leaving a "/model " nobody meant to finish standing in the
//     box. It qualifies takesArgs at the accept path alone: the parser still reads the flag above it,
//     so the argument form "/model qwen" is untouched (an argument token never reaches the accept
//     path — caretSlashToken completes a NAME).
//
//   - whileRunning — the verb is safe to run while a worker is working, because nothing it does
//     needs this session's engine quiescent: it either only REPORTS, or — the Schedule pair
//     /schedule and /schedule-stop — writes only to the scheduler library, whose Schedules fire as
//     separate headless runs (ADR 0033), or — /sub-agents-server — moves where the NEXT delegation is
//     spawned, which no sub-agent already in flight can be reached by (ADR 0045). Any of the three:
//     no engine mutation, no worker of its own, no quiescent boundary needed. /git carries it for a
//     fourth reason: mid-run its run only says that git actions wait for the Turn to end, where a
//     queued /git would open the picker at some later idle nobody asked for. /bg carries it for a
//     fifth: its launch runs off the loop and the engine copies what it reads under the Agent's
//     bind lock, so it starts beside a running Turn — though it still queues behind another launch,
//     a git action or a queued command, which the hold set's launch question decides for it
//     (engineHolds.canLaunchBg). Every other verb is idle-only and is queued mid-run to run at the
//     next idle (Model.queueCommand) instead of running (parsedInput.safeWhileRunning is where the
//     flag is read, and /confine's reporting FORM is the one nuance it adds).
//
//   - noRecall — a sent invocation of this verb is NEVER recorded as a recallable prompt, in memory
//     or on disk. The session-reset pair /clear and /new carry it because recall exists so a line
//     can be handed back and re-sent with one ⏎, and a walk that hands back a session wipe arms that
//     gesture with the one action nothing undoes. /settings carries it for the other reason a line is
//     not worth handing back: it opens a pane and changes nothing, so a recalled invocation would
//     spend a walk step on a keystroke the human can retype. Every other sent line — messages,
//     Interjections, every other whole-line /command — stays recallable (parsedInput.recallable is
//     where the flag is read).
//
//   - opensExchange — running this verb opens an Exchange with the model, so it answers to the
//     refusing holds (exchangeRefusal) and the heartbeat's gate as a typed message does: /continue
//     and /compact are refused with the hold's note while a refusing hold stands, and with
//     upstreamBlockNote while there is nothing to send to — that refusal also checks the server at
//     once, but unlike a typed message the verb is not re-run when it answers
//     (parsedInput.opensExchange is where the flag is read). Every other verb is purely local and stays live while the server is away —
//     switching to another server is the one useful thing to do with an unreachable one — and
//     /model consults the heartbeat itself, because "which models are served" is a question only a
//     reachable server can answer (modelSwitchBlocked owns that ladder).
//
//   - touchesServer — the verb switches the session's server or actuates it, so the actuation latch
//     refuses it while a launcher verb is in flight: the server is mid-restart, and there is nothing
//     stable to switch (actuationBlocked, ADR 0029 D5). /bg carries it too: its launch reads the
//     Agent off the loop (holdBgLaunch), which a completing load's move would re-point beside it.
//     The opensExchange pair is refused under the latch for the neighbouring reason — there is
//     nothing to send to — but through the one hold question every Exchange opener asks
//     (exchangeRefusal), so a future verb that opens an Exchange waits out the latch, and every
//     other refusing hold, by declaring opensExchange alone.
//
//   - gatedByEffort — the verb is only worth offering when the bound model has a thinking-effort
//     dial, so the dropdown DROPS its row when detection says there is none (ADR 0060 D5). /effort
//     is the only row of that shape. It gates PRESENTATION alone: the registry and the parser stay
//     complete, so a hand-typed /effort still routes and answers with a note saying the model
//     reports no dial. Absence is the whole signal — there is no greyed-out disabled row — and the
//     footer's effort segment is dropped by the same fact, so menu and footer can never disagree.
//
// parseArgs is the verb's own grammar, for the rows whose arguments are richer than a token list.
// parseInput calls it with the verb's tokens and puts what it returns on parsedInput.verbArgs,
// whole and opaque; the row's run reads it back as its own type through [typedVerb]. A nil hook means
// the verb has no grammar beyond the tokens themselves (parsedInput.args) or the line's raw tail
// (parsedInput.rest — /schedule's prompt), which is every other row. A hook that cannot parse what
// it was given returns its own zero value beside an error carrying the usage line, and the router
// reports that line rather than driving the verb.
//
// run is what the verb DOES once [Model.runCommand]'s gates have let the line through: the verb's
// own method, named through the adapter that hands it the part of the line it reads (commandrun.go
// — [bareVerb], [tokenVerb], [restVerb], [typedVerb], [actuationVerb]). Every row carries one
// (TestEveryCommandRowRuns), so a verb cannot be parsed and offered and then do nothing. It stays a
// field apart from parseArgs because the two run at different moments — the parse when the line is
// classified, the run only after the gates — and it lives on the row alone: parsedInput carries the
// verb's name, never its run, because a parsed line can sit in the session view (deferredCommands) and a
// func value there is state the copy-per-Update Model need not hold (ADR 0011).
type commandSpec struct {
	name             string
	summary          string
	takesArgs        bool
	runsBareAtAccept bool
	whileRunning     bool
	noRecall         bool
	opensExchange    bool
	touchesServer    bool
	gatedByEffort    bool
	parseArgs        func([]string) (any, error)
	run              commandRun
}

// verbGrammar adapts one verb's own parse — a function from argument tokens to that verb's argument
// type — into the commandSpec.parseArgs hook's opaque shape, so a row can name its grammar directly
// (parseArgs: verbGrammar(parseConfine)) instead of wrapping it by hand. It is the write side of the
// one opaque args value; [verbArgsOf] is the read side, and the two are inverse.
func verbGrammar[T any](parse func([]string) (T, error)) func([]string) (any, error) {
	return func(args []string) (any, error) { return parse(args) }
}

// commandSpecs is THE registry of "/" verbs, in display order (alphabetical — see below): one table
// feeding both the parser (matchCommand recognises every name) and the dropdown
// (commandSuggestions renders every row, summaries included), so the two can no longer
// drift apart. The parser intercepts a line only when its first whitespace token is exactly
// "/<verb>" for a verb in this table; any other slash-prefixed line is treated as an ordinary
// message (never silently swallowed).
//
// /new is an alias of /clear — both verbs are recognised here and both rows run the same
// context-reset logic (startNewSession). /sessions opens the history-browser overlay (idle-only and
// synchronous like /clear); /rename names THIS session instead of a browsed one —
// with an argument it takes what was typed, and BARE it asks the model for a title (autotitle.go),
// which is the reason it is idle-only: that bare form issues a completion, and a completion fired
// into a live Exchange would contend with the answer being streamed. /model and /server open the
// shared picker (picker.go)
// the same way — /server over what config.yaml names, /model over the Launch profiles the
// llama-launcher config defines when the launcher is configured and over what the upstream
// advertises when it is not. That first offering is the one whose accept does not finish on the
// Update loop: it runs a blocking launcher verb behind the actuation latch instead (actuation.go,
// ADR 0029).
//
// /unload-model and /stop-server are that same latch without an overlay: they take no argument because
// there is nothing to choose — both act on the server this session is talking to and on nothing else,
// which is what keeps the one mistake available here (stopping somebody else's server) off the table.
// Their NAMES carry that object, which is why they are offered like every other row: "/stop" alone
// reads as "stop the running turn" (which is Esc) and "/unload" names nothing at all, so the two were
// briefly kept off the menu — but the hazard lived in the silence of those names, not in the verbs,
// and naming what they act on removes it at the source. A verb the human cannot discover is a verb
// they will not find.
//
// /schedule and /schedule-stop are the standing-instruction pair (ADR 0033): the first puts a prompt
// on a cycle, the second takes one off it. They are the only verbs here that are BOTH argument-taking
// and safe while a worker works — a Schedule is created in the scheduler library and fires as a
// separate headless run, so nothing they do touches this session's engine, and the tick that would
// contend with a live Exchange is deferred by the host's Gate rather than by this table. /schedule's
// prompt form reads the raw tail of the line rather than its tokens (parsedInput.rest), because a
// prompt is text the human wrote, not a token list to be re-spaced.
//
// /color-scheme is the palette verb (colorscheme.go, ADR 0040): bare it lists what this session can
// switch to, with a name it switches — persisting the key and repainting on the same keypress, the
// settings pane's own validate → persist → apply — and `export <name>` writes an editable copy of a
// built-in into the human's schemes folder. Idle-only like every other verb that writes config, and
// argument-taking like /confine, whose grammar it follows down to the usage line.
//
// /skills is that same pair for the skill catalog (skills.go, skillscmd.go, ADR 0065): bare it
// reports what discovery found — mid-run as readily as at idle, since it only reads — and
// `export <id>` writes an editable copy of a SHIPPED skill into the user's global library, where it
// shadows the embedded original (ADR 0032). Only that second form needs a quiescent engine, which
// is the /confine nuance again and the reason safeWhileRunning reads the parsed LINE.
//
// /effort is the Thinking-effort dial (ADR 0050, amended by ADR 0060): it opens a picker of the
// levels the bound model itself reports, a picked level layers a session override above that model
// profile's own `thinking.effort:`, and the picker's `auto` row drops the override so the profile's
// setting stands again. It reads no arguments at all — the level word grammar it used to carry was
// DELETED with the picker rather than deprecated, because a half-removed parser is worse than
// either end state — so its menu row RUNS at accept like /clear's. It is safe while a worker works
// for the reason the Schedule pair is: the override reaches the model on the NEXT request, so
// setting it mid-run changes nothing about the Turn already in flight and is precisely when a human
// wants it.
//
// /undo is the two-step revert of the agent's own file writes (undo.go, ADR 0051): bare it PREVIEWS
// what putting the last exchange's writes back would do, `confirm` executes exactly that preview.
// Argument-taking like /confine, whose grammar and usage line it follows, and idle-only for the one
// reason none of the reporting verbs are: it mutates the workspace, and the group it would revert
// is the one a running Step is still writing into.
//
// /redo is /undo's mirror over the stack a revert fills (undo.go, ADR 0074): bare it PREVIEWS what
// putting the last `/undo confirm` back would do, `confirm` executes exactly that preview. It reads
// /undo's grammar, carries /undo's idle-only rule for /undo's reason, and holds only until the next
// exchange writes — a redo across newer work would re-apply an old tree over what was just asked
// for, so that exchange clears the stack.
//
// /panel is the side panel's verb (sidepanel.go, ADR 0110): bare it reports `ui.side-panel.show`
// and each section's mode, `on|off|auto` sets the show mode, `pin|unpin|hide <section>` sets one
// section's mode (`unpin` is `auto`), and `width <n>|reset` sets `ui.side-panel.width` or returns it
// to its default (adr-0110-amend-1108) — every write going through the seams the panel's own pin
// glyph, its separator and the settings pane use, so a setting changed by command reads the same in
// the file and on the screen. Its grammar follows /skills' down to the posture: the report answers mid-run, and
// both writing forms are idle-only like every other verb that writes config. It is not a watch verb
// (watchVerbs): a watch runs only the verbs that read what the view already holds, and this one
// writes config — save its `width <n>|reset` form, which a watch runs ([isWatchPanelWidth]) because
// the column's width is the viewer's own layout, never the watched session's.
//
// /settings opens the configuration pane (settings.go): every config key with the value this run
// resolved for it, over the binary's declarative key registry (ADR 0035). Idle-only and modal like
// /sessions, and noRecall like the reset pair — it opens a surface rather than saying anything to the
// model, so a recalled invocation would only spend a walk step.
//
// /usage opens the token-accounting report (usage.go): what the main agent and every sub-agent have
// spent this session, and the session's own total. It is noRecall for /settings' reason — it opens a
// surface rather than saying anything to the model — but, unlike every other pane-opening verb, it is
// safe while a worker works: it reads the folds the Model already holds, calls nothing, and the
// question it answers is one a human asks precisely while an agent is burning tokens.
//
// /inspect opens the raw-protocol pane (inspector.go): the request bodies and response payloads of
// the recent model calls, as the provider put them on the wire — read back as prose by default, with
// ctrl+r for the bytes themselves. It carries /usage's two flags for
// /usage's two reasons — noRecall because it opens a surface rather than saying anything to the
// model, and whileRunning because it reads a ring the Model already holds and calls nothing, which
// is what makes it answerable exactly while the traffic worth reading is being made. It is armed by
// the `ui.inspector` config key and offered whether or not that key is on: a verb withheld until a
// key is set is a verb nobody finds the key for, and the pane's own first row names it.
//
// /mcp opens the report of the process's MCP servers (mcppane.go, ADR 0111 decision 9): each one's
// transport, source, state, tool count and a failed one's cause, read off the MCP fold. It carries
// /usage's two flags for /usage's two reasons, and it is a watch verb (watchVerbs): it reads only
// what the view already holds, which under a watch is the watched process's own fold.
//
// /help prints the registry itself as a transcript note (help.go): one line per row of this table
// with its summary, then the key legend in the prompt box's own vocabulary. It reads only this
// table and the editor's key-disambiguation flag, so it carries /usage's two flags for /usage's two
// reasons — whileRunning because it calls nothing and touches no engine, and noRecall because a
// recalled invocation would only spend a walk step on a line the human can retype.
//
// /sub-agents-server picks the `servers:` entry this session's DELEGATIONS run on (picker.go, ADR
// 0045): bare it opens a picker over the configured entries, with a name it takes that entry, and
// either way the choice is recorded as the `sub-agents-server:` key. It is /server's grammar — one
// optional name, the picker as the bare form — for a different question, and it parts from /server
// on the one flag that matters: it is safe while a worker works. Retargeting moves where the NEXT
// delegation is spawned and cannot reach a sub-agent already in flight, so the moment a human wants
// it is precisely the moment an orchestration is running.
//
// Order is display order, and it is ALPHABETICAL — declared here in the literal rather than sorted
// at render time, because this table is the registry and the order the dropdown reads is one of the
// things it declares. A menu the human can scan without knowing the table is worth more than any
// hand-curated grouping, and it settles where a future verb goes without a judgement call.
// TestCommandSpecsReadAlphabetically pins it, so a row added out of place fails loudly instead of
// quietly un-sorting the menu.
//
// The table is filled in init rather than by its declaration, the house pattern pickerOfferings set
// (picker.go): the rows' run fields name Model methods that read the table back (/help's runHelp →
// helpNote → commandSpecs), a reference loop the compiler refuses as an initialization cycle for a
// variable's initializer and permits for an init function. The cost is the one rule that pattern
// carries: no package-level variable may read commandSpecs — or anything that consults it, such as
// commandByName or parseInput — in its own declaration, because every declaration is initialized
// before init runs and would see an empty table.
var commandSpecs []commandSpec

func init() {
	commandSpecs = []commandSpec{
		{name: "advice", summary: "what advice the model saw, by Turn", whileRunning: true, noRecall: true, run: bareVerb(Model.runAdviceCommand)},
		{name: bgVerb, summary: "start a recipe in the background — /bg /<recipe> <text>", takesArgs: true, whileRunning: true, touchesServer: true, run: restVerb(Model.runBg)},
		{name: "clear", summary: "reset the model's memory of this session", noRecall: true, run: bareVerb(Model.startNewSession)},
		{name: "color-scheme", summary: "list, switch or export the screen's colour schemes", takesArgs: true, parseArgs: verbGrammar(parseColorScheme), run: typedVerb(Model.runColorScheme)},
		{name: "compact", summary: "summarise the conversation to reclaim context", opensExchange: true, run: bareVerb(Model.runCompact)},
		{name: "confine", summary: "report or change auto mode's blast radius", takesArgs: true, whileRunning: true, parseArgs: verbGrammar(parseConfine), run: typedVerb(Model.runConfine)},
		{name: "continue", summary: "ask the model to keep going", opensExchange: true, run: bareVerb(Model.runContinue)},
		{name: "effort", summary: "set how hard the model thinks — a picker of this model's levels", whileRunning: true, gatedByEffort: true, run: bareVerb(Model.runEffortCommand)},
		{name: "fork", summary: "branch a new session from one of this session's prompts", run: bareVerb(Model.runFork)},
		{name: "git", summary: "git actions on the workspace — fetch, pull, push, sync, switch, rebase", whileRunning: true, run: bareVerb(Model.runGitCommand)},
		{name: "help", summary: "list the commands and keys", whileRunning: true, noRecall: true, run: bareVerb(Model.runHelp)},
		{name: "inspect", summary: "the recent wire traffic, readable — ctrl+r for the raw bytes", whileRunning: true, noRecall: true, run: bareVerb(Model.runInspectCommand)},
		{name: "mcp", summary: "the MCP servers — transport, source, state and tools", whileRunning: true, noRecall: true, run: bareVerb(Model.runMCPCommand)},
		{name: "model", summary: "switch model — the launcher's profiles, or what the server serves", takesArgs: true, runsBareAtAccept: true, touchesServer: true, run: tokenVerb(Model.runModelCommand)},
		{name: "new", summary: "start a fresh conversation (same as /clear)", noRecall: true, run: bareVerb(Model.startNewSession)},
		{name: panelVerb, summary: "set the side panel — on|off|auto, pin|unpin|hide <section>, or width <n>|reset (bare = report)", takesArgs: true, whileRunning: true, parseArgs: verbGrammar(parsePanel), run: typedVerb(Model.runPanelCommand)},
		{name: "redo", summary: "put back what the last /undo removed (bare = preview)", takesArgs: true, parseArgs: verbGrammar(parseRedo), run: typedVerb(Model.runRedo)},
		{name: "rename", summary: "rename this session (bare = ask the model)", takesArgs: true, run: tokenVerb(Model.runRename)},
		{name: "schedule", summary: "run a prompt on a cycle (bare = list what is live)", takesArgs: true, whileRunning: true, run: restVerb(Model.runSchedule)},
		{name: "schedule-stop", summary: "take a schedule off the clock", whileRunning: true, run: bareVerb(Model.runScheduleStop)},
		{name: "server", summary: "switch to another configured server", takesArgs: true, runsBareAtAccept: true, touchesServer: true, run: tokenVerb(Model.runServerCommand)},
		{name: "sessions", summary: "browse, resume, rename or delete saved sessions", run: bareVerb(Model.openSessionBrowser)},
		{name: "settings", summary: "view the configuration this session resolved", noRecall: true, run: bareVerb(Model.runSettingsCommand)},
		{name: "skills", summary: "list the available skills, or export a shipped one", takesArgs: true, runsBareAtAccept: true, whileRunning: true, parseArgs: verbGrammar(parseSkills), run: typedVerb(Model.runSkillsCommand)},
		{name: "stop-server", summary: "stop the server this session is on", touchesServer: true, run: actuationVerb(verbStop)},
		{name: "sub-agents-server", summary: "pick the servers: entry that takes delegations (bare = pick)", takesArgs: true, runsBareAtAccept: true, whileRunning: true, run: tokenVerb(Model.runSubAgentsServerCommand)},
		{name: "thinking", summary: "the model's plain thinking — the main agent, or the viewed run", whileRunning: true, noRecall: true, run: bareVerb(Model.runThinkingCommand)},
		{name: "undo", summary: "put back the files the last exchange wrote (bare = preview)", takesArgs: true, parseArgs: verbGrammar(parseUndo), run: typedVerb(Model.runUndo)},
		{name: "unload-model", summary: "free the model of the server this session is on", touchesServer: true, run: actuationVerb(verbUnload)},
		{name: "usage", summary: "session token usage — main agent and every sub-agent", whileRunning: true, noRecall: true, run: bareVerb(Model.runUsageCommand)},
		{name: "version", summary: "show the apogee version", whileRunning: true, run: bareVerb(Model.runVersion)},
		{name: "workflows", summary: "the session's workflows — stages, items, each item's output and conversation", whileRunning: true, run: bareVerb(Model.openWorkflows)},
	}
}

// parseInput classifies a raw input line. A blank line yields a kindMessage with empty text
// (the caller ignores it).
//
// known reports whether a bare token names a skill in the catalog — the seam that keeps this
// layer pure, since the catalog is Model state. It is consulted for a kindMessage only, and only
// after the whole-input command rule has had its say: a command verb SHADOWS a skill of the same
// id, so "/clear" alone stays the command even in a workspace that ships a skill called clear. A
// nil predicate means no catalog is wired (or the caller does not care), and no skill reference
// is extracted.
func parseInput(raw string, known func(string) bool) parsedInput {
	trimmed := strings.TrimSpace(raw)
	if cmd, rest, ok := matchCommand(trimmed); ok {
		parsed := parsedInput{kind: kindCommand, command: cmd}
		args := strings.Fields(rest)
		if spec, found := commandByName(cmd); found {
			if spec.takesArgs {
				// A verb that does not read its arguments carries neither form (commandSpec).
				parsed.args, parsed.rest = args, rest
			}
			if spec.parseArgs != nil {
				// The verb's own grammar, declared on its row: the parse travels whole and opaque,
				// so this layer never learns which verbs have one (commandSpec.parseArgs).
				parsed.verbArgs, parsed.err = spec.parseArgs(args)
			}
		}
		return parsed
	}
	if token, ok := soleUnknownSlash(trimmed, known); ok {
		return parsedInput{kind: kindUnknownSlash, text: token}
	}
	// The skill grammar is scanned ONCE and read twice — the ids that travel with the message, the
	// spans that paint it — and both offsets and text come from the same trimmed line, since
	// internal/refs locates tokens without touching the text they came from. That is what makes
	// skillSpans offsets into parsedInput.text, and so into the entry the submit path stores.
	fileRefs := refs.FileRefs(trimmed)
	skills := refs.SkillSpans(trimmed, known)
	return parsedInput{
		kind:       kindMessage,
		text:       trimmed,
		fileRefs:   fileRefs,
		skillIDs:   refs.Names(skills),
		skillSpans: skillTokenSpans(skills),
	}
}

// withRecipe marks a message line that opens with a Recipe skill's "/<id>" — isRecipe names the
// skills that carry one — as that recipe's launch: recipe holds the id, and the id leaves skillIDs,
// since a launched recipe's body is never attached. It is a step AFTER [parseInput] rather than
// part of it because the parse's signature is shared by every caller that only wants the grammar;
// the recipe verdict is the send path's alone. Any other line comes back unchanged — a command, a
// refusal, a recipe token later in the text (which attaches its body as any skill's does), and a
// line whose leading skill carries no recipe.
func (p parsedInput) withRecipe(isRecipe func(string) bool) parsedInput {
	if p.kind != kindMessage {
		return p
	}
	id, ok := refs.LeadingSkill(p.text, isRecipe)
	if !ok {
		return p
	}
	p.recipe = id
	kept := make([]string, 0, len(p.skillIDs))
	for _, skill := range p.skillIDs {
		if skill != id {
			kept = append(kept, skill)
		}
	}
	p.skillIDs = kept
	return p
}

// userInput is the message line as the engine is handed it. A recipe line is spelled the way the
// engine keys a launch on (domain.UserInput): the recipe's id FIRST in SkillIDs and the text opening
// with its "/<id>", which the parse keeps in place — so the Driver says "launch" without a field of
// its own, and the other skills the line names still ride behind it. The pending images ride as
// Images.
func (p parsedInput) userInput() domain.UserInput {
	ids := p.skillIDs
	if p.recipe != "" {
		ids = append([]string{p.recipe}, p.skillIDs...)
	}
	return domain.UserInput{Text: p.text, FileRefs: p.fileRefs, SkillIDs: ids, Images: p.images}
}

// soleUnknownSlash reports the lone "/word" of an input that is nothing but that word and names
// nothing this build can act on: no parser verb, no catalog skill. It is the typo
// guard's whole rule, and it is deliberately narrow — the ONLY input it claims is one the human
// can have meant as an invocation and nothing else, so every real message keeps travelling
// untouched:
//
//   - "/code-adit"          → guarded: a mistyped skill (or command) that would otherwise be sent
//     to the model verbatim, which is exactly the confusion this guard exists to end;
//   - "/code-adit the parser" → a message: more than the one token means prose, whatever it opens
//     with (the mid-message "/word is prose" rule of internal/refs, unchanged);
//   - "/clear", "/grill-me" → not unknown: a verb matchCommand recognises never reaches here, and a
//     token `known` confirms is an ordinary message that happens to invoke a skill (edge default:
//     an input that is ONLY a skill token sends);
//
// A bare "/" carries no word at all and stays a message: there is no token to name back, and the
// human is mid-thought rather than mistaken.
func soleUnknownSlash(trimmed string, known func(string) bool) (string, bool) {
	if len(trimmed) < 2 || trimmed[0] != '/' || strings.ContainsAny(trimmed, " \t\n\r") {
		return "", false
	}
	if _, _, ok := matchCommand(trimmed); ok {
		return "", false
	}
	if known != nil && known(trimmed[1:]) {
		return "", false
	}
	return trimmed, true
}

// unknownSlashNote words the refusal a kindUnknownSlash earns instead of a send. token is the line
// as typed, leading slash included, and the note names it back so the human sees WHICH word failed
// to resolve — a typo'd skill id differs from a mistyped verb only in the spelling, and the fix is
// the same either way.
func unknownSlashNote(token string) string {
	return "unknown command or skill: " + token + " — nothing sent"
}

// commandByName looks a verb up in commandSpecs by its bare name (no leading slash). It is the one
// membership test over the table: the parser asks it what a line opens with, the dropdown's accept
// path asks it what an accepted row DOES (a takesArgs verb completes unless it also runs bare, every
// other verb runs on the spot), and the merged menu asks it which skill ids a command verb shadows.
func commandByName(name string) (commandSpec, bool) {
	for _, c := range commandSpecs {
		if c.name == name {
			return c, true
		}
	}
	return commandSpec{}, false
}

// CommandSummaries is every commandSpecs summary, in table order — the one-line text the palette
// paints beside each verb while the human types it. It exists for the driver tests: a pane marker
// they wait on right after a slash command must not be a substring of any summary, or the palette
// row satisfies the wait before the pane has opened. The table itself stays unexported.
func CommandSummaries() []string {
	summaries := make([]string, 0, len(commandSpecs))
	for _, c := range commandSpecs {
		summaries = append(summaries, c.summary)
	}
	return summaries
}

// verbArgsOf reads the opaque argument parse back as the type the verb's own grammar produced. A
// line whose verb declares no grammar — and a line asked for a type other than the one its hook
// returned — yields that type's zero value, which is deliberate: every grammar here words its BARE
// form as its zero value (confineStatus, a scheme listing, a resolution report, an /undo preview),
// so a reader can ask without first testing which verb it holds. It is the read side of
// parsedInput.verbArgs; [verbGrammar] is the write side.
func verbArgsOf[T any](p parsedInput) T {
	value, _ := p.verbArgs.(T)
	return value
}

// safeWhileRunning reports whether this parsed command LINE may be driven while a worker works.
// It is the whole of the per-command policy, in one pure place both ⏎ (stageInterjection) and the
// dropdown's accept (acceptAutocomplete) read, so the menu's "— runs at idle" tag and what the key
// actually does — run now, or queue for the next idle — can never disagree.
//
// Four tests, because the policy is about the line and not only about the verb. The verb's own
// commandSpec.whileRunning says it does nothing this session's engine must be quiescent for —
// /version, /skills, /confine report, and the Schedule pair /schedule, /schedule-stop touches only
// the scheduler library (ADR 0033, see commandSpecs). Three of those verbs then add the same
// nuance, once each: /confine's STATUS form reports (Engine.ConfineToWorkspace is goroutine-safe,
// read under the engine's own confineMu), while "/confine off|on" swaps Auto's blast radius under a
// Step that is already dispatching tool calls and is idle-only for the same reason /clear is;
// /skills' LISTING answers from disk alone, while "/skills export <id>" writes a folder into the
// user's library and is idle-only like every other config-writing form; and bare /panel reports
// the side panel's settings, while "/panel on|off|auto", "/panel pin|unpin|hide <section>" and
// "/panel width <n>|reset" write `ui.side-panel.*` and are idle-only for /skills export's reason. Each grammar's zero value
// IS its reporting form (confineStatus, skillsList, panelReport), so those three tests read true
// for every other verb without naming one — and an argument error, which every one of these parses
// reports as the zero value, stays runnable so a mistyped line earns its usage line mid-run exactly
// as it does at idle. A /bg line reads true here too, but the gate asks the hold set's launch
// question of it first (engineHolds.commandRunnable, canLaunchBg), because a /bg typed while
// another launch holds must still queue.
func (p parsedInput) safeWhileRunning() bool {
	spec, ok := commandByName(p.command)
	return ok && spec.whileRunning &&
		verbArgsOf[confineArgs](p).action == confineStatus &&
		verbArgsOf[skillsArgs](p).action == skillsList &&
		verbArgsOf[panelArgs](p).action == panelReport
}

// opensExchange reports whether driving this parsed command LINE would open an Exchange with the
// model. It is the one place commandSpec.opensExchange is read on the send path — runCommand's hold
// gate (exchangeRefusal) and its heartbeat gate — so /continue and /compact answer to a refusing hold
// and to an unreachable server as a typed message does (refused, the server checked at once), save
// that a refused verb is not re-run when the server answers. A verb the table does not carry opens nothing, for the same reason a missing spec
// reads not-safe-while-running: the table is the authority.
func (p parsedInput) opensExchange() bool {
	spec, ok := commandByName(p.command)
	return ok && spec.opensExchange
}

// recallable reports whether this parsed command LINE is recorded as a recallable prompt. It is
// the one place the noRecall flag is read, so every send path that records agrees on the answer:
// an unrecognised verb never reaches a record site as a kindCommand, and reads recallable for the
// same reason a missing spec reads not-safe-while-running — the table is the authority, and a name
// it does not carry carries no policy either.
func (p parsedInput) recallable() bool {
	spec, ok := commandByName(p.command)
	return !ok || !spec.noRecall
}

// matchCommand reports the recognised command verb when trimmed's first whitespace token is
// "/<verb>" for a verb of commandSpecs, together with everything that followed it —
// the line's RAW tail, split into argument tokens by the caller. Only a takesArgs verb reads it
// (parseInput hands it on as parsedInput.args and .rest); for every other verb it is surplus and
// ignored (as it always was). Splitting is left to the caller because one verb wants the tail
// unsplit: /schedule's argument is a prompt, and re-joining tokens would re-space the human's text.
// The verb itself is delimited by a space or
// a tab, never a newline — so a multi-line message whose first line is "/clear" stays a message,
// as it did before arguments existed.
func matchCommand(trimmed string) (string, string, bool) {
	if !strings.HasPrefix(trimmed, "/") {
		return "", "", false
	}
	first := firstCommandToken(trimmed)
	rest := ""
	if len(first) < len(trimmed) {
		rest = trimmed[len(first)+1:]
	}
	c, ok := commandByName(strings.TrimPrefix(first, "/"))
	if !ok {
		return "", "", false
	}
	return c.name, rest, true
}

// firstCommandToken returns everything before s's first space or tab — the piece matchCommand
// looks up in commandSpecs, and the whole of what "the verb" means to the parser.
//
// It is exported to the package rather than inlined because the parser is not its only reader: the
// merged "/" menu's shadow guard (slashSuggestions, autocomplete.go) must drop exactly the skills
// this cut would hand to a command, and the two layers reading the SAME rule is what stops them
// disagreeing. They did disagree: the guard once compared a WHOLE skill id against the registry, so
// a repo-supplied id of "confine off --save" was offered as an ordinary skill row and then parsed
// as /confine with arguments. Newlines are deliberately not cut on, because matchCommand does not
// cut on them either — a multi-line message whose first line is "/clear" stays a message.
func firstCommandToken(s string) string {
	if i := strings.IndexAny(s, " \t"); i >= 0 {
		return s[:i]
	}
	return s
}

// ----------------------------------------------------------------------------
// /confine — the blast-radius command's argument grammar
// ----------------------------------------------------------------------------

// confineAction is the subcommand of a parsed /confine line: what the user asked the command to
// do. The zero value is confineStatus, so a bare "/confine" reports rather than changes anything.
type confineAction int

const (
	confineStatus confineAction = iota // report the backend, its capabilities, and the effective setting
	confineOff                         // run Auto unconfined — the user's explicit "I am the sandbox"
	confineOn                          // re-enable confinement
)

// String names the action as the user typed it, for error text and test output.
func (a confineAction) String() string {
	switch a {
	case confineOff:
		return "off"
	case confineOn:
		return "on"
	default:
		return "status"
	}
}

// confineArgs is the parsed argument list of a /confine line: the action asked for, and whether
// the user also asked to persist this host's acknowledgement (--save, meaningful only with off —
// "off" alone changes the running Session and writes nothing).
type confineArgs struct {
	action confineAction
	save   bool
}

// confineUsage is the one-line grammar every /confine argument error carries, so a mistyped
// subcommand teaches the syntax instead of vanishing.
const confineUsage = "usage: /confine [status] | /confine off [--save] | /confine on"

// parseConfine parses the argument tokens that followed a "/confine" verb. No arguments means
// status (report, change nothing). An unrecognised subcommand, an unrecognised argument, or a
// --save that is not persisting an "off" is an error carrying confineUsage — never a silent
// no-op, because a user who mistyped the one command that widens Auto's blast radius must not
// be left believing it took effect.
func parseConfine(args []string) (confineArgs, error) {
	parsed := confineArgs{action: confineStatus}
	rest := args
	if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		switch rest[0] {
		case "status":
			parsed.action = confineStatus
		case "off":
			parsed.action = confineOff
		case "on":
			parsed.action = confineOn
		default:
			return confineArgs{}, fmt.Errorf("unknown /confine subcommand %q. %s", rest[0], confineUsage)
		}
		rest = rest[1:]
	}
	for _, arg := range rest {
		if arg != "--save" {
			return confineArgs{}, fmt.Errorf("unrecognised /confine argument %q. %s", arg, confineUsage)
		}
		parsed.save = true
	}
	if parsed.save && parsed.action != confineOff {
		return confineArgs{}, fmt.Errorf(
			"--save persists this host's acknowledgement and applies only to /confine off, not /confine %s. %s",
			parsed.action, confineUsage)
	}
	return parsed, nil
}

// ----------------------------------------------------------------------------
// /color-scheme — the palette command's argument grammar
// ----------------------------------------------------------------------------

// colorSchemeAction is the subcommand of a parsed /color-scheme line. The zero value is
// colorSchemeList, so a bare "/color-scheme" reports what there is to choose from rather than
// changing the screen — the /confine posture, and for the same reason: the verb that changes
// something must be the one the human spelled out.
type colorSchemeAction int

const (
	colorSchemeList   colorSchemeAction = iota // name every scheme this session can switch to
	colorSchemeSwitch                          // load a scheme by name, persisting the choice
	colorSchemeExport                          // write an editable copy of a built-in to the schemes folder
)

// colorSchemeArgs is the parsed argument list of a /color-scheme line: what was asked for, and the
// scheme name it was asked of (empty for the bare listing, which names nothing).
type colorSchemeArgs struct {
	action colorSchemeAction
	name   string
}

// colorSchemeUsage is the one-line grammar every /color-scheme argument error carries, so a
// mistyped line teaches the syntax instead of switching to a scheme nobody asked for.
const colorSchemeUsage = "usage: /color-scheme | /color-scheme <name> | /color-scheme export <name>"

// parseColorScheme parses the argument tokens that followed a "/color-scheme" verb. No arguments
// means the listing. One token is a scheme NAME to switch to — any name, because a scheme this
// build cannot find is a forgiving load with a warning rather than a parse error (ADR 0040 design
// call 8), and refusing it here would put the parser in the business of knowing what is on disk.
// "export" is the one reserved first token, and it takes exactly one name.
//
// Everything else — a bare "export", a name with tokens after it — is an error carrying
// colorSchemeUsage rather than a guess: two tokens are as likely a mistyped subcommand as a scheme
// whose name has a space in it (schemes are file basenames, so it is neither).
func parseColorScheme(args []string) (colorSchemeArgs, error) {
	switch {
	case len(args) == 0:
		return colorSchemeArgs{action: colorSchemeList}, nil
	case args[0] == "export":
		if len(args) != 2 {
			return colorSchemeArgs{}, fmt.Errorf("/color-scheme export takes exactly one scheme name. %s", colorSchemeUsage)
		}
		return colorSchemeArgs{action: colorSchemeExport, name: args[1]}, nil
	case len(args) == 1:
		return colorSchemeArgs{action: colorSchemeSwitch, name: args[0]}, nil
	default:
		return colorSchemeArgs{}, fmt.Errorf("unknown /color-scheme subcommand %q. %s", args[0], colorSchemeUsage)
	}
}

// ----------------------------------------------------------------------------
// /undo and /redo — the revert commands' argument grammar
// ----------------------------------------------------------------------------

// undoAction is the subcommand of a parsed /undo — or /redo — line, one type because the two verbs
// read one grammar. The zero value is undoPreviewOnly, so a bare
// "/undo" describes what it WOULD put back and changes nothing — the /confine and /color-scheme
// posture, sharpened by what this verb does: the only line that touches the human's files
// is the one they spelled out (ADR 0051, ratified call 4).
type undoAction int

const (
	undoPreviewOnly undoAction = iota // describe the top exchange group; touch nothing
	undoConfirm                       // revert exactly the step the preview described
)

// String names the action as the user typed it, so a message that reports one — a test failure
// included — names the form the human would have written rather than an ordinal.
func (a undoAction) String() string {
	if a == undoConfirm {
		return "confirm"
	}
	return "preview"
}

// undoUsage and redoUsage are the one-line grammars a /undo or /redo argument error carries, so a
// mistyped confirmation teaches the syntax instead of being read as one.
const (
	undoUsage = "usage: /undo | /undo confirm"
	redoUsage = "usage: /redo | /redo confirm"
)

// parseUndo parses the argument tokens that followed an "/undo" verb, and parseRedo those of the
// mirror verb. Both read the same two-step grammar over their own stack — which is why they share
// one action type — and each teaches its own usage line.
func parseUndo(args []string) (undoAction, error) {
	return parseRevert("/undo", undoUsage, args)
}

func parseRedo(args []string) (undoAction, error) {
	return parseRevert("/redo", redoUsage, args)
}

// parseRevert is the grammar both revert verbs read. No arguments means the preview. "confirm" is
// the ONLY word that executes, and it must stand alone: anything else is an error carrying the
// verb's usage rather than a guess, because the two mistakes this grammar can make are moving files
// nobody asked to move and silently not moving files somebody did.
func parseRevert(verb, usage string, args []string) (undoAction, error) {
	switch {
	case len(args) == 0:
		return undoPreviewOnly, nil
	case len(args) > 1:
		return undoPreviewOnly, fmt.Errorf("%s takes at most one argument. %s", verb, usage)
	case args[0] == "confirm":
		return undoConfirm, nil
	default:
		return undoPreviewOnly, fmt.Errorf("unknown %s argument %q. %s", verb, args[0], usage)
	}
}

// skillTokenSpans reduces located tokens to the bare byte ranges a sent block paints — the render
// half of a [refs.Span] pair, and the half refs.Names throws away. It keeps one span per OCCURRENCE
// where refs.Names de-dupes by name, because painting is about where the words are: a skill named
// twice is invoked once and lights up twice. It is the one render-typed adapter over the shared
// grammar: the parse itself lives in internal/refs, and this turns its spans into the screen type.
func skillTokenSpans(spans []refs.Span) []skillSpan {
	if len(spans) == 0 {
		return nil
	}
	out := make([]skillSpan, 0, len(spans))
	for _, sp := range spans {
		out = append(out, skillSpan{start: sp.Start, end: sp.End})
	}
	return out
}
