package tui

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/airiclenz/apogee/internal/agent"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/skills"
	"github.com/airiclenz/apogee/internal/stubllm"
	"github.com/airiclenz/apogee/internal/tools"
)

// ----------------------------------------------------------------------------
// The chat mini-language parser (command.go)
// ----------------------------------------------------------------------------

func TestParseInputCommands(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in   string
		verb string
	}{
		{"/clear", "clear"},
		{"/new", "new"}, // alias of /clear — recognised as its own verb, routed to the same logic
		{"/compact", "compact"},
		{"/continue", "continue"},
		{"/confine", "confine"},
		{"/version", "version"},
		{"/version now", "version"},    // surplus args ignored, like /clear
		{"  /clear  ", "clear"},        // surrounding whitespace is trimmed
		{"/clear extra args", "clear"}, // trailing args ignored (these commands take none)
	}
	for _, c := range cases {
		got := parseInput(c.in, nil)
		if got.kind != kindCommand || got.command != c.verb {
			t.Errorf("parseInput(%q) = {kind:%v cmd:%q}, want command %q", c.in, got.kind, got.command, c.verb)
		}
	}
}

// TestCommandTableDrivesParserAndMenu pins the one-registry guarantee: commandSpecs is the only
// list of "/" verbs, so a verb can never be offered by the dropdown while the parser has never
// heard of it (or vice versa). Every row parses, and every row is offered.
func TestCommandTableDrivesParserAndMenu(t *testing.T) {
	t.Parallel()
	for _, spec := range commandSpecs {
		t.Run(spec.name, func(t *testing.T) {
			t.Parallel()
			verb, _, ok := matchCommand("/" + spec.name)
			if !ok {
				t.Fatalf("matchCommand(%q) was not recognised; every registry row parses", "/"+spec.name)
			}
			if verb != spec.name {
				t.Errorf("matchCommand(%q) verb = %q, want %q", "/"+spec.name, verb, spec.name)
			}
		})
	}

	// The parser's verb set survived the merge intact: every row of the registry is a real command.
	var parsed []string
	for _, spec := range commandSpecs {
		parsed = append(parsed, spec.name)
	}
	wantParsed := []string{
		"advice", "bg", "clear", "color-scheme", "compact", "confine", "continue", "effort", "fork", "git", "help", "inspect",
		"mcp", "model", "new", "panel", "redo", "rename", "schedule", "schedule-stop", "server", "sessions", "settings", "skills",
		"stop-server", "sub-agents-server", "thinking", "undo", "unload-model", "usage", "version", "workflows"}
	if !reflect.DeepEqual(parsed, wantParsed) {
		t.Errorf("parser verbs = %v, want %v", parsed, wantParsed)
	}

	// The empty partial lists EVERY row, in table order, with its cells read off the same table — no
	// verb of the registry is withheld from the menu when the moment allows it (the one gated row,
	// /effort, is offered here because the model reports a dial). The row is CELLS, not one
	// concatenated label:
	// the verb, its summary and the (here empty, because idle) idle-only tag, each its own column.
	var want []string
	var wantCells []popupRow
	for _, spec := range commandSpecs {
		want = append(want, spec.name)
		wantCells = append(wantCells, popupRow{"/" + spec.name, spec.summary, ""})
	}
	var got []string
	var gotCells []popupRow
	for _, it := range commandSuggestions("", false, true) {
		got = append(got, it.value)
		gotCells = append(gotCells, it.cells)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("commandSuggestions(\"\") = %v, want every offered row in table order %v", got, want)
	}
	if !reflect.DeepEqual(gotCells, wantCells) {
		t.Errorf("cells = %q, want them read off the table %q", gotCells, wantCells)
	}
}

// ----------------------------------------------------------------------------
// /effort — the thinking-effort verb (effort.go's popup and its accept)
// ----------------------------------------------------------------------------

// dialledEffort is a bound model that reports a dial and nothing else about it — the llama.cpp
// /props sighting, whose chat template proves the dial exists and names no vocabulary, which is what
// makes the picker fall back to the canonical four.
func dialledEffort() domain.EffortSupport {
	return domain.EffortSupport{Supported: true, Dialect: domain.EffortDialectKwargs}
}

// openEffortPicker drives "/effort" through the real key path against a model with the given dial and
// hands back the Model it left, so a test asserts on the pane a human would be looking at rather than
// on a picker some helper opened behind the verb's back.
func openEffortPicker(t *testing.T, eng *fakeEngine, support domain.EffortSupport) Model {
	t.Helper()
	m := newTestModelEng(t, eng, testOpts)
	m.hb.effort = support
	m.input.SetValue("/effort")
	m, cmd := stepCmd(t, m, keyEnter())
	if cmd != nil {
		t.Error("/effort returned a Cmd; it is synchronous and must not launch a worker")
	}
	if m.state != stateIdle {
		t.Errorf("state = %v, want idle (/effort must not launch a worker)", m.state)
	}
	return m
}

// The verb ASKS rather than reads: the level-word grammar is deleted (ADR 0060 D7), so /effort opens
// the popup and — until a row is taken — has moved nothing and said nothing.
func TestEffortCommandOpensThePicker(t *testing.T) {
	t.Parallel()
	eng := &fakeEngine{effortProfile: domain.EffortLow}
	m := openEffortPicker(t, eng, dialledEffort())

	if !m.picker.open || m.picker.kind != pickerEffort {
		t.Fatalf("picker = {open:%v kind:%v}, want the effort picker up", m.picker.open, m.picker.kind)
	}
	if got := eng.effortsSet(); len(got) != 0 {
		t.Errorf("SetEffortOverride calls = %v, want none until a row is accepted", got)
	}
	if got := lastNote(m); got != "" {
		t.Errorf("note = %q, want none — the pane is the answer", got)
	}
}

// A model with no dial keeps the verb ROUTABLE and answers it with one note: the menu withholds the
// row (ADR 0060 D5), but a hand-typed line still lands, and a verb that resolved and then did nothing
// would read as a broken command rather than as an absent dial.
func TestEffortWithoutADialAnswersWithOneNote(t *testing.T) {
	t.Parallel()
	eng := &fakeEngine{effortProfile: domain.EffortLow}
	m := openEffortPicker(t, eng, domain.EffortSupport{})

	if m.picker.open {
		t.Errorf("picker kind %v opened over a model with no dial", m.picker.kind)
	}
	if got := lastNote(m); got != noEffortDialNote {
		t.Errorf("note = %q, want %q", got, noEffortDialNote)
	}
	if got := eng.effortsSet(); len(got) != 0 {
		t.Errorf("SetEffortOverride calls = %v, want none — there is no dial to move", got)
	}
}

// TestEffortPickerAcceptDrivesTheEngineDoor is the run half, over the rows a human walks to: a level
// row reaches Engine.SetEffortOverride as itself, the appended "auto" row reaches it as the zero
// value that CLEARS the override, and every accept closes the pane on the binding resolution — both
// layers named, because a level means one thing as an override and another as a profile setting.
func TestEffortPickerAcceptDrivesTheEngineDoor(t *testing.T) {
	t.Parallel()
	reported := domain.EffortSupport{
		Supported: true,
		Dialect:   domain.EffortDialectReasoning,
		Efforts:   []string{"none", "low", "high"},
		Default:   "low",
	}
	cases := []struct {
		name     string
		support  domain.EffortSupport
		profile  domain.ThinkingEffort
		override domain.ThinkingEffort // what the session already carried before the pick
		down     int                   // ↓ presses before ⏎
		wantSet  []domain.ThinkingEffort
		wantNote string
	}{
		{
			name:     "the highlighted first row is the first level offered",
			support:  dialledEffort(),
			wantSet:  []domain.ThinkingEffort{domain.EffortOff},
			wantNote: "thinking effort: off (session override: off; profile: —)",
		},
		{
			name:     "a level layers above the profile",
			support:  dialledEffort(),
			profile:  domain.EffortLow,
			down:     3, // off, low, medium, HIGH
			wantSet:  []domain.ThinkingEffort{domain.EffortHigh},
			wantNote: "thinking effort: high (session override: high; profile: low)",
		},
		{
			name:     "the auto row clears the override with the zero value",
			support:  dialledEffort(),
			profile:  domain.EffortLow,
			override: domain.EffortHigh,
			down:     4, // past the canonical four, onto "auto"
			wantSet:  []domain.ThinkingEffort{""},
			wantNote: "thinking effort: low (session override: —; profile: low)",
		},
		{
			name:     "a reported set is picked in the server's own words",
			support:  reported,
			down:     2, // none, low, HIGH
			wantSet:  []domain.ThinkingEffort{domain.EffortHigh},
			wantNote: "thinking effort: high (session override: high; profile: —)",
		},
		{
			name:     "auto sits under a reported set too",
			support:  reported,
			override: domain.EffortHigh,
			down:     3, // past the three levels the server reported
			wantSet:  []domain.ThinkingEffort{""},
			wantNote: "thinking effort: the model's own default (session override: —; profile: —)",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			eng := &fakeEngine{effortProfile: c.profile, effortOverride: c.override}
			m := openEffortPicker(t, eng, c.support)
			for range c.down {
				m = step(t, m, keyDown())
			}

			m, cmd := stepCmd(t, m, keyEnter())

			if cmd != nil {
				t.Error("the accept returned a Cmd; it moves session state and launches no worker")
			}
			if m.picker.open {
				t.Error("the accept left the picker open")
			}
			if got := eng.effortsSet(); !slices.Equal(got, c.wantSet) {
				t.Errorf("SetEffortOverride calls = %v, want %v", got, c.wantSet)
			}
			if got := lastNote(m); got != c.wantNote {
				t.Errorf("note = %q, want %q", got, c.wantNote)
			}
		})
	}
}

// /effort is safe while a worker works, unlike /confine beside it in the table — the pane opens over
// a running Exchange and its accept moves the dial — because the override is read when the NEXT
// request is built: a level set mid-Turn changes nothing about the one in flight, and mid-Turn is
// exactly when a human notices the model is thinking too hard.
func TestEffortRunsWhileTheWorkerWorks(t *testing.T) {
	t.Parallel()
	eng := &fakeEngine{effortProfile: domain.EffortLow}
	m := newTestModelEng(t, eng, testOpts)
	m.hb.effort = dialledEffort()
	m.input.SetValue("open the exchange")
	m, _ = stepCmd(t, m, keyEnter())
	if m.state != stateRunning {
		t.Fatalf("precondition: state = %v, want running", m.state)
	}

	m.input.SetValue("/effort")
	m = step(t, m, keyEnter())
	if !m.picker.open || m.picker.kind != pickerEffort {
		t.Fatalf("picker = {open:%v kind:%v}, want the effort picker up mid-Exchange", m.picker.open, m.picker.kind)
	}

	m = step(t, m, keyDown()) // off → low
	m = step(t, m, keyDown()) // low → medium
	m = step(t, m, keyDown()) // medium → high
	m = step(t, m, keyEnter())

	if got := eng.effortsSet(); !slices.Equal(got, []domain.ThinkingEffort{domain.EffortHigh}) {
		t.Errorf("SetEffortOverride calls = %v, want [high] — the pick lands mid-Exchange too", got)
	}
	if got := lastNote(m); got != "thinking effort: high (session override: high; profile: low)" {
		t.Errorf("note = %q, want the resolution stated mid-run", got)
	}
	if m.state != stateRunning {
		t.Errorf("state = %v, want the Exchange still running (the verb touches no worker)", m.state)
	}
}

// firstCommandToken is the parser's cut, and the menu's guard borrows it — so what it cuts on is a
// contract, not an implementation detail. A space or a tab ends the verb; a NEWLINE does not, which
// is what keeps a multi-line message whose first line reads "/clear" a message rather than a
// command.
func TestFirstCommandTokenIsTheParsersCut(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"/clear":              "/clear",
		"/confine off --save": "/confine",
		"/schedule\t1m auto":  "/schedule",
		"/clear\nmore":        "/clear\nmore", // a newline is not a boundary: the line stays a message
		" leading":            "",
		"":                    "",
	}
	for in, want := range cases {
		if got := firstCommandToken(in); got != want {
			t.Errorf("firstCommandToken(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestNoSkillIDCanOutParseABuiltinVerb pins the agreement the shadow guard exists for, across the
// WHOLE registry rather than one verb: for every command apogee ships, a catalog id that opens with
// that verb and carries arguments — the shape a hostile repo would write into `.apogee/skills`,
// which loads unconditionally and re-scans mid-session — is read by the parser as that command, and
// is therefore withheld from the merged menu. The two halves are asserted together on purpose: the
// first is the premise (accepting the row WOULD run the verb) and the second is the guard, so a
// future change that moves one without the other fails here instead of silently reopening the hole.
//
// The ids used here can no longer enter a catalog at all — skills.validate refuses an id that is
// not one token — but the guard is the second layer, and a defence in depth is only worth having if
// it is tested at its own level.
func TestNoSkillIDCanOutParseABuiltinVerb(t *testing.T) {
	t.Parallel()
	for _, spec := range commandSpecs {
		t.Run(spec.name, func(t *testing.T) {
			t.Parallel()
			id := spec.name + " off --save"

			verb, rest, ok := matchCommand("/" + id)
			if !ok || verb != spec.name {
				t.Fatalf("matchCommand(%q) = (%q, ok=%v), want the verb %q — the premise of the guard",
					"/"+id, verb, ok, spec.name)
			}
			if rest != "off --save" {
				t.Errorf("matchCommand(%q) tail = %q, want the arguments the verb would receive", "/"+id, rest)
			}

			m := Model{opts: Options{Skills: fakeSkillCatalog{skills: []skills.Skill{
				{ID: id, DisplayName: spec.name, Summary: "looks like a skill"},
			}}}}
			for _, it := range m.slashSuggestions("", "") {
				if it.skill {
					t.Errorf("the merged menu offered %q, which the parser reads as /%s", it.value, spec.name)
				}
			}
		})
	}
}

// TestCommandSpecsReadAlphabetically pins the dropdown's order at its source. The table IS the
// display order — commandSuggestions renders it as it stands, no render-time sort — so a verb added
// in the wrong place would quietly un-sort the menu; this fails loudly instead.
func TestCommandSpecsReadAlphabetically(t *testing.T) {
	t.Parallel()
	names := make([]string, 0, len(commandSpecs))
	for _, spec := range commandSpecs {
		names = append(names, spec.name)
	}

	if !slices.IsSorted(names) {
		t.Errorf("commandSpecs order = %v, want alphabetical", names)
	}
}

// Drift guard on the recall carve-out: exactly the session-reset pair and the pure-UI panes
// (/settings, /usage, /inspect, /thinking, /advice, /mcp, /help) are withheld from the walk. The flag is easy to copy onto a neighbouring row
// and impossible to notice once there — a verb that quietly stopped being recallable would look like
// recall losing lines — so the set is pinned by name rather than by count.
func TestOnlyResetAndPureUIVerbsAreNotRecallable(t *testing.T) {
	t.Parallel()
	var got []string
	for _, spec := range commandSpecs {
		if spec.noRecall {
			got = append(got, spec.name)
		}
	}

	if want := []string{"advice", "clear", "help", "inspect", "mcp", "new", "settings", "thinking", "usage"}; !reflect.DeepEqual(got, want) {
		t.Errorf("noRecall verbs = %v, want exactly %v — every other sent line stays recallable", got, want)
	}
}

// Drift guard on the Exchange gate: exactly /continue and /compact open an Exchange with the model,
// so exactly those two answer to an unreachable server the way a typed message does (runCommand
// reads the flag through parsedInput.opensExchange). It replaced a name comparison written in
// commandrun.go, where forgetting a verb failed nothing a human could see — the verb simply ran
// into a dead upstream — so the set is pinned by name here rather than by count.
func TestOnlyTheCannedTurnAndCompactionOpenAnExchange(t *testing.T) {
	t.Parallel()
	var got []string
	for _, spec := range commandSpecs {
		if spec.opensExchange {
			got = append(got, spec.name)
		}
	}

	if want := []string{"compact", "continue"}; !reflect.DeepEqual(got, want) {
		t.Errorf("opensExchange verbs = %v, want exactly %v — every other verb is purely local", got, want)
	}
}

// Drift guard on the server set and on the latch that reads it. actuationBlocked used to carry a
// six-name list of its own, pinned by nothing: a verb added to the namespace and forgotten there
// ran straight into a server mid-restart and said nothing about it. Both halves are pinned — the
// flag's own set, and the verbs the latch refuses because of it — because the second is the one a
// reader of the latch actually asks about. The verbs that open an Exchange are not among them: they
// wait out the latch through the one hold question every Exchange opener asks (exchangeRefusal,
// TestEveryExchangeOpenerWaitsOutEveryRefusingHold).
func TestTheActuationLatchRefusesExactlyTheServerVerbs(t *testing.T) {
	t.Parallel()
	var touching []string
	for _, spec := range commandSpecs {
		if spec.touchesServer {
			touching = append(touching, spec.name)
		}
	}
	if want := []string{"bg", "model", "server", "stop-server", "unload-model"}; !reflect.DeepEqual(touching, want) {
		t.Errorf("touchesServer verbs = %v, want exactly %v", touching, want)
	}

	var blocked []string
	for _, spec := range commandSpecs {
		if actuationBlocked(spec.name) {
			blocked = append(blocked, spec.name)
		}
	}
	want := []string{"bg", "model", "server", "stop-server", "unload-model"}
	if !reflect.DeepEqual(blocked, want) {
		t.Errorf("latch-blocked verbs = %v, want exactly %v — everything else stays live", blocked, want)
	}

	if actuationBlocked("no-such-verb") {
		t.Error("the latch blocked a name the table does not carry, want it live: the table is the authority")
	}
}

// TestEveryCommandRowRuns pins that what a verb DOES lives on its row: runCommand has no per-verb
// switch to fall back on, so a row without a run would parse, be offered by the menu and pass every
// gate, and then do nothing at all.
func TestEveryCommandRowRuns(t *testing.T) {
	t.Parallel()
	for _, spec := range commandSpecs {
		if spec.run == nil {
			t.Errorf("/%s carries no run — a recognised verb that drives nothing", spec.name)
		}
	}
}

// Structural guard on the grammar hook. A verb whose arguments are richer than a token list
// declares its own parse on its own row (commandSpec.parseArgs) instead of in a second switch keyed
// by name, and three things follow. A hook only ever sees arguments the parser hands over, so a
// hook on a row that does not take arguments is dead code. Every grammar here words its BARE form
// as a report rather than an error, which is what lets verbArgsOf answer the zero value for a line
// the hook never ran for. And the set carrying one is named: it is exactly the switch that was
// deleted, so a further grammar is a deliberate edit at this line rather than a silent one.
func TestOnlyTheGrammarVerbsCarryAParseArgsHook(t *testing.T) {
	t.Parallel()
	var got []string
	for _, spec := range commandSpecs {
		if spec.parseArgs == nil {
			continue
		}
		got = append(got, spec.name)

		if !spec.takesArgs {
			t.Errorf("/%s carries a parseArgs hook but not takesArgs — the parser would never call it", spec.name)
		}
		if _, err := spec.parseArgs(nil); err != nil {
			t.Errorf("/%s bare = %v, want no error — a bare grammar verb reports, it does not refuse", spec.name, err)
		}
	}

	if want := []string{"color-scheme", "confine", "panel", "redo", "skills", "undo"}; !reflect.DeepEqual(got, want) {
		t.Errorf("verbs with a grammar of their own = %v, want exactly %v", got, want)
	}
}

// The two verbs that act on the session's server are ordinary rows: named for what they act on,
// /stop-server and /unload-model carry no ambiguity to guard against, so the dropdown offers them on
// the bare "/" and on every prefix of their own names — a verb the human cannot discover is a verb
// they will not find. The busy menu offers them too, tagged (the row below pins the tag itself).
func TestServerVerbsAreOffered(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ partial, want string }{
		{"", "stop-server"},
		{"", "unload-model"},
		{"s", "stop-server"},
		{"st", "stop-server"},
		{"stop", "stop-server"},
		{"stop-server", "stop-server"},
		{"u", "unload-model"},
		{"un", "unload-model"},
		{"unload", "unload-model"},
		{"unload-model", "unload-model"},
	} {
		for _, busy := range []bool{false, true} {
			var got []string
			for _, it := range commandSuggestions(tc.partial, busy, true) {
				got = append(got, it.value)
			}
			if !containsString(got, tc.want) {
				t.Errorf("commandSuggestions(%q, busy=%v) = %v, want /%s offered",
					tc.partial, busy, got, tc.want)
			}
		}
	}
}

// The merged "/" dropdown the human actually sees offers them as well — one registry feeds it, so a
// row the table declares reaches the menu whole.
func TestSlashMenuOffersTheServerVerbs(t *testing.T) {
	t.Parallel()
	m := newTestModel(t)
	for _, tc := range []struct{ typed, want string }{
		{"/", "stop-server"},
		{"/", "unload-model"},
		{"/s", "stop-server"},
		{"/st", "stop-server"},
		{"/u", "unload-model"},
		{"/un", "unload-model"},
	} {
		m.input.SetValue(tc.typed)
		ac := m.computeAutocomplete(m.caretByteOffset())
		var got []string
		for _, it := range ac.items {
			got = append(got, it.value)
		}
		if !containsString(got, tc.want) {
			t.Errorf("typing %q offers %v, want /%s among them", tc.typed, got, tc.want)
		}
	}
}

// While a worker works the menu still offers every verb — hiding half the namespace mid-run is the
// ISSUES #12 symptom — but the rows that cannot run there say so. The tag follows commandSpecs'
// whileRunning column exactly, so a future verb flipping that flag needs no second edit here.
func TestCommandSuggestionsTagIdleOnlyRowsWhileBusy(t *testing.T) {
	t.Parallel()
	rows := commandSuggestions("", true, true)
	if len(rows) != len(commandSpecs) {
		t.Fatalf("rows = %d, want every one of the %d verbs listed while busy", len(rows), len(commandSpecs))
	}
	for i, it := range rows {
		spec := commandSpecs[i]
		tagged := containsString(it.cells, idleOnlyTag)
		if tagged == spec.whileRunning {
			t.Errorf("row %q cells = %q; tagged = %v, want %v (whileRunning = %v)",
				spec.name, it.cells, tagged, !spec.whileRunning, spec.whileRunning)
		}
	}
}

// A model with no thinking-effort dial is not offered a way to set one: the menu DROPS /effort's row
// rather than greying it out, because absence is the whole signal (ADR 0060 D5). The gate follows
// commandSpecs' gatedByEffort column, so every ungated verb stays offered either way, and it reaches
// only as far as the dropdown — the registry and the parser are untouched below.
func TestCommandSuggestionsHideEffortWithoutADial(t *testing.T) {
	t.Parallel()

	for _, partial := range []string{"", "e", "eff", "effort"} {
		for _, supported := range []bool{false, true} {
			var got []string
			for _, it := range commandSuggestions(partial, false, supported) {
				got = append(got, it.value)
			}
			if offered := containsString(got, "effort"); offered != supported {
				t.Errorf("commandSuggestions(%q, effortSupported=%v) = %v; /effort offered = %v, want %v",
					partial, supported, got, offered, supported)
			}
		}
	}

	// The gate withholds the gated row and nothing else: a bare partial still lists every other verb
	// of the registry when the dial is absent.
	var offered []string
	for _, it := range commandSuggestions("", false, false) {
		offered = append(offered, it.value)
	}
	for _, spec := range commandSpecs {
		if spec.gatedByEffort {
			continue
		}
		if !containsString(offered, spec.name) {
			t.Errorf("/%s was withheld from the dial-less menu %v, want every ungated verb offered",
				spec.name, offered)
		}
	}
}

// The merged "/" menu the human actually sees reads the gate off the landed beat, so the row appears
// and disappears with the bound model rather than with a setting.
func TestSlashMenuHidesEffortWithoutADial(t *testing.T) {
	t.Parallel()

	for _, supported := range []bool{false, true} {
		m := newTestModel(t)
		m.hb.effort = domain.EffortSupport{Supported: supported, Dialect: domain.EffortDialectKwargs}

		var got []string
		for _, it := range m.slashSuggestions("eff", "") {
			got = append(got, it.value)
		}
		if offered := containsString(got, "effort"); offered != supported {
			t.Errorf("slashSuggestions(\"eff\") with supported=%v = %v; /effort offered = %v, want %v",
				supported, got, offered, supported)
		}
	}
}

// Hiding the row never un-routes the verb: a hand-typed /effort still parses as the command whatever
// the bound model reports, because parseInput reads the registry and knows nothing of the menu's
// gate. That is what lets the typed verb answer with its own note instead of being read as a message.
func TestTypedEffortStillParsesWithoutADial(t *testing.T) {
	t.Parallel()

	got := parseInput("/effort", nil)
	if got.kind != kindCommand || got.command != "effort" {
		t.Fatalf("parseInput(%q) = {kind:%v cmd:%q}, want the /effort command however the menu is gated",
			"/effort", got.kind, got.command)
	}
}

// safeWhileRunning is asked about the parsed LINE, not the verb: /confine reports under one form
// and mutates Auto's blast radius under the other, and only the report is boundary-free.
func TestSafeWhileRunningReadsTheLine(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in   string
		want bool
	}{
		{"/version", true},
		{"/help", true},
		{"/advice", true},
		{"/skills", true},
		{"/confine", true},
		{"/confine status", true},
		{"/confine bogus", true}, // a usage-line report, not a mutation (parseConfine's error path)
		{"/confine off", false},
		{"/confine off --save", false},
		{"/confine on", false},
		{"/clear", false},
		{"/new", false},
		{"/sessions", false},
		{"/rename", false}, // the bare form issues a completion of its own
		{"/rename my own name", false},
		{"/compact", false},
		{"/continue", false},
	}
	for _, c := range cases {
		t.Run(c.in, func(t *testing.T) {
			t.Parallel()
			parsed := parseInput(c.in, nil)
			if parsed.kind != kindCommand {
				t.Fatalf("parseInput(%q).kind = %v, want a command", c.in, parsed.kind)
			}
			if got := parsed.safeWhileRunning(); got != c.want {
				t.Errorf("safeWhileRunning(%q) = %v, want %v", c.in, got, c.want)
			}
		})
	}
}

func TestParseInputUnknownSlashIsMessage(t *testing.T) {
	t.Parallel()
	// An unrecognised /verb is NOT a command — a message that merely CONTAINS a "/" word (a path,
	// a typo, an unparsed "/skill foo") is sent to the agent verbatim, never silently swallowed.
	// The sole-token case is the typo guard's, and has its own test below.
	for _, in := range []string{"/skill foo", "/unknown and more", "/usr/local/bin matters", "/"} {
		got := parseInput(in, nil)
		if got.kind != kindMessage {
			t.Errorf("parseInput(%q).kind = %v, want message", in, got.kind)
		}
	}
}

// ----------------------------------------------------------------------------
// The sole-token typo guard
// ----------------------------------------------------------------------------

// An input that is NOTHING BUT one "/word" naming no verb and no skill is its own kind: the router
// refuses it with a note instead of sending it, which is what stops a typo'd "/code-adit" — or, in
// the issue that spawned this, a "/skills" the build did not yet have — from reaching the model as
// prose. Everything else keeps its old classification exactly.
func TestParseInputSoleUnknownSlash(t *testing.T) {
	t.Parallel()
	known := knownSkills("grill-me", "clear")
	cases := []struct {
		name string
		in   string
		want inputKind
	}{
		{"typo'd skill id", "/code-adit", kindUnknownSlash},
		{"typo'd command verb", "/comapct", kindUnknownSlash},
		{"whitespace around it still counts", "  /code-adit  ", kindUnknownSlash},
		{"the retired picker verb is an unknown word like any other", "/skill", kindUnknownSlash},
		{"a lone path names nothing either", "/usr/local/bin", kindUnknownSlash},
		{"a real command is a command", "/clear", kindCommand},
		{"a known skill token is a message", "/grill-me", kindMessage},
		{"more than the one token is a message", "/code-adit the parser", kindMessage},
		{"a second line makes it a message", "/code-adit\nplease", kindMessage},
		{"a bare slash is a message", "/", kindMessage},
		{"ordinary prose is a message", "fix /code-adit please", kindMessage},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := parseInput(c.in, known)
			if got.kind != c.want {
				t.Fatalf("parseInput(%q).kind = %v, want %v", c.in, got.kind, c.want)
			}
			if got.kind == kindUnknownSlash && got.text != strings.TrimSpace(c.in) {
				t.Errorf("guarded text = %q, want the token as typed %q", got.text, strings.TrimSpace(c.in))
			}
		})
	}

	// With no catalog wired nothing resolves, so the guard still only claims the sole-token form.
	if got := parseInput("/grill-me", nil); got.kind != kindUnknownSlash {
		t.Errorf("parseInput(/grill-me, nil).kind = %v, want the guard (no catalog ⇒ nothing resolves)", got.kind)
	}
}

// The note names the word that failed to resolve — a typo is fixed by seeing it. The retired
// /skill picker verb has no special case left: a sole "/skill" earns the same generic refusal as
// any other word naming nothing.
func TestUnknownSlashNote(t *testing.T) {
	t.Parallel()
	for _, token := range []string{"/code-adit", "/skill"} {
		got := unknownSlashNote(token)
		if !strings.Contains(got, token) || !strings.Contains(got, "unknown command or skill") {
			t.Errorf("unknownSlashNote(%s) = %q, want it to name the token as unknown", token, got)
		}
	}
}

func TestParseInputMessageExtractsFileRefs(t *testing.T) {
	t.Parallel()
	got := parseInput("look at @main.go and @internal/agent/loop.go please", nil)
	if got.kind != kindMessage {
		t.Fatalf("kind = %v, want message", got.kind)
	}
	if got.text != "look at @main.go and @internal/agent/loop.go please" {
		t.Errorf("text was rewritten: %q (the literal @tokens must stay so the model sees them)", got.text)
	}
	want := []string{"main.go", "internal/agent/loop.go"}
	if !reflect.DeepEqual(got.fileRefs, want) {
		t.Errorf("fileRefs = %v, want %v", got.fileRefs, want)
	}
}

// ----------------------------------------------------------------------------
// Inline "/id" skill tokens — the second half of the mini-language
// ----------------------------------------------------------------------------

// knownSkills builds the catalog predicate parseInput resolves inline "/token"s against, from a
// literal set of ids — the pure-layer stand-in for Model.knownSkillID.
func knownSkills(ids ...string) func(string) bool {
	set := make(map[string]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}
	return func(id string) bool { return set[id] }
}

// A message keeps its skill tokens IN the text (the @ref posture) and reports them as references,
// while the whole-input command rule still wins outright — a command verb SHADOWS a skill of the
// same id.
func TestParseInputSkillTokens(t *testing.T) {
	t.Parallel()
	known := knownSkills("grill-me", "clear")

	got := parseInput("/grill-me check @main.go", known)
	if got.kind != kindMessage {
		t.Fatalf("kind = %v, want message", got.kind)
	}
	if want := "/grill-me check @main.go"; got.text != want {
		t.Errorf("text = %q, want %q (the /token stays in place)", got.text, want)
	}
	if want := []string{"grill-me"}; !reflect.DeepEqual(got.skillIDs, want) {
		t.Errorf("skillIDs = %v, want %v", got.skillIDs, want)
	}
	if want := []string{"main.go"}; !reflect.DeepEqual(got.fileRefs, want) {
		t.Errorf("fileRefs = %v, want %v", got.fileRefs, want)
	}

	// "clear" is both a command verb and (here) a skill id: the command wins, and no skill
	// reference is extracted from a line the parser never treats as a message.
	cmd := parseInput("/clear", known)
	if cmd.kind != kindCommand || cmd.command != "clear" {
		t.Fatalf("parseInput(/clear) = {kind:%v cmd:%q}, want the clear command", cmd.kind, cmd.command)
	}
	if len(cmd.skillIDs) != 0 {
		t.Errorf("a command carried skill refs: %v", cmd.skillIDs)
	}
	// The same id mid-message is an ordinary skill reference again.
	if got := parseInput("please /clear the mess", known); !reflect.DeepEqual(got.skillIDs, []string{"clear"}) {
		t.Errorf("mid-message /clear skillIDs = %v, want [clear]", got.skillIDs)
	}
}

// ----------------------------------------------------------------------------
// /confine — the one verb with arguments
// ----------------------------------------------------------------------------

func TestParseInputConfineGrammar(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   string
		want confineArgs
	}{
		{"bare is status", "/confine", confineArgs{action: confineStatus}},
		{"explicit status", "/confine status", confineArgs{action: confineStatus}},
		{"off is session-only", "/confine off", confineArgs{action: confineOff}},
		{"off saves the host", "/confine off --save", confineArgs{action: confineOff, save: true}},
		{"on re-confines", "/confine on", confineArgs{action: confineOn}},
		{"whitespace tolerated", "  /confine   off   --save  ", confineArgs{action: confineOff, save: true}},
		{"tab separated", "/confine\toff", confineArgs{action: confineOff}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := parseInput(c.in, nil)
			if got.kind != kindCommand || got.command != "confine" {
				t.Fatalf("parseInput(%q) = {kind:%v cmd:%q}, want the confine command", c.in, got.kind, got.command)
			}
			if got.err != nil {
				t.Fatalf("parseInput(%q).err = %v, want nil", c.in, got.err)
			}
			if confine := verbArgsOf[confineArgs](got); confine != c.want {
				t.Errorf("parseInput(%q).confine = %+v, want %+v", c.in, confine, c.want)
			}
		})
	}
}

func TestParseInputConfineArgumentErrors(t *testing.T) {
	t.Parallel()
	// Every bad-argument form stays a COMMAND carrying an error, so the router can report the
	// usage line: neither swallowed silently nor forwarded to the agent as a message.
	cases := []struct {
		name string
		in   string
	}{
		{"unknown subcommand", "/confine sideways"},
		{"unknown flag", "/confine off --force"},
		{"save without a subcommand", "/confine --save"},
		{"save on status", "/confine status --save"},
		{"save on on", "/confine on --save"},
		{"stray argument", "/confine off please"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := parseInput(c.in, nil)
			if got.kind != kindCommand || got.command != "confine" {
				t.Fatalf("parseInput(%q) = {kind:%v cmd:%q}, want the confine command", c.in, got.kind, got.command)
			}
			if got.err == nil {
				t.Fatalf("parseInput(%q).err = nil, want an argument error", c.in)
			}
			if !strings.Contains(got.err.Error(), confineUsage) {
				t.Errorf("parseInput(%q).err = %q, want it to carry %q", c.in, got.err, confineUsage)
			}
			if confine := verbArgsOf[confineArgs](got); confine != (confineArgs{}) {
				t.Errorf("parseInput(%q).confine = %+v, want the zero value on an error", c.in, confine)
			}
		})
	}
}

// The /color-scheme grammar has three accepting branches and one refusing one, and the split
// between the last two is the whole of what the parser decides: one token is a NAME (any name — a
// scheme this build cannot find is a forgiving load, not a parse error), two tokens are only ever
// "export <name>".
func TestParseInputColorSchemeArguments(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   string
		want colorSchemeArgs
	}{
		{"bare lists", "/color-scheme", colorSchemeArgs{action: colorSchemeList}},
		{"a name switches", "/color-scheme light", colorSchemeArgs{action: colorSchemeSwitch, name: "light"}},
		{"an unknown name still parses", "/color-scheme solarized",
			colorSchemeArgs{action: colorSchemeSwitch, name: "solarized"}},
		{"export takes a name", "/color-scheme export dark",
			colorSchemeArgs{action: colorSchemeExport, name: "dark"}},
		{"whitespace tolerated", "  /color-scheme   export   dark  ",
			colorSchemeArgs{action: colorSchemeExport, name: "dark"}},
		{"tab separated", "/color-scheme\tlight", colorSchemeArgs{action: colorSchemeSwitch, name: "light"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := parseInput(c.in, nil)
			if got.kind != kindCommand || got.command != "color-scheme" {
				t.Fatalf("parseInput(%q) = {kind:%v cmd:%q}, want the color-scheme command", c.in, got.kind, got.command)
			}
			if got.err != nil {
				t.Fatalf("parseInput(%q).err = %v, want nil", c.in, got.err)
			}
			if scheme := verbArgsOf[colorSchemeArgs](got); scheme != c.want {
				t.Errorf("parseInput(%q).colorScheme = %+v, want %+v", c.in, scheme, c.want)
			}
		})
	}
}

func TestParseInputColorSchemeArgumentErrors(t *testing.T) {
	t.Parallel()
	// The refusing branch, and the reason it exists: a line the parser cannot read must never be
	// guessed into a switch, because a wrong guess repaints the screen and writes the config.
	cases := []struct {
		name string
		in   string
	}{
		{"export with no name", "/color-scheme export"},
		{"export with two names", "/color-scheme export dark light"},
		{"a name with a stray token", "/color-scheme light please"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := parseInput(c.in, nil)
			if got.kind != kindCommand || got.command != "color-scheme" {
				t.Fatalf("parseInput(%q) = {kind:%v cmd:%q}, want the color-scheme command", c.in, got.kind, got.command)
			}
			if got.err == nil {
				t.Fatalf("parseInput(%q).err = nil, want an argument error", c.in)
			}
			if !strings.Contains(got.err.Error(), colorSchemeUsage) {
				t.Errorf("parseInput(%q).err = %q, want it to carry %q", c.in, got.err, colorSchemeUsage)
			}
			if scheme := verbArgsOf[colorSchemeArgs](got); scheme != (colorSchemeArgs{}) {
				t.Errorf("parseInput(%q).colorScheme = %+v, want the zero value on an error", c.in, scheme)
			}
		})
	}
}

func TestParseInputBlankIsEmptyMessage(t *testing.T) {
	t.Parallel()
	got := parseInput("   ", nil)
	if got.kind != kindMessage || got.text != "" {
		t.Errorf("parseInput(blank) = {kind:%v text:%q}, want empty message", got.kind, got.text)
	}
}

// ----------------------------------------------------------------------------
// /bg — a recipe started in the background (ADR 0089 D1)
// ----------------------------------------------------------------------------

// runBgLine types line, sends it, and folds back the /bg launch's answer when the send made one —
// the Cmd's messages run off the loop and the bgStartedMsg among them is stepped in, as the program
// would.
func runBgLine(t *testing.T, m Model, line string) Model {
	t.Helper()
	m.input.SetValue(line)
	m, cmd := stepCmd(t, m, keyEnter())
	for _, msg := range cmdMsgs(cmd) {
		if started, ok := msg.(bgStartedMsg); ok {
			m = step(t, m, started)
		}
	}
	return m
}

// cmdMsgs runs cmd and every Cmd a batch of it carries, returning the messages they produced.
func cmdMsgs(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	batch, ok := msg.(tea.BatchMsg)
	if !ok {
		return []tea.Msg{msg}
	}
	var out []tea.Msg
	for _, c := range batch {
		out = append(out, cmdMsgs(c)...)
	}
	return out
}

// /bg /<recipe> <text> hands the engine a background launch of that recipe with the text after its
// token, opens no Exchange, and notes the id the workflow started under.
func TestBgStartsARecipeInTheBackground(t *testing.T) {
	t.Parallel()
	eng := &fakeEngine{startRecipeFn: func(context.Context, domain.RecipeLaunch) (string, error) {
		return testWorkflowID, nil
	}}
	m := newTestModelEng(t, eng, recipeOpts())

	m = runBgLine(t, m, "/bg /audit internal/  deep")

	want := []domain.RecipeLaunch{{SkillID: "audit", Text: "internal/  deep", Background: true}}
	if got := eng.launches(); !reflect.DeepEqual(got, want) {
		t.Fatalf("StartRecipe calls = %+v, want %+v", got, want)
	}
	if len(eng.submitted) != 0 || m.state != stateIdle {
		t.Errorf("submitted %v in state %v; want no Exchange opened", eng.submitted, m.state)
	}
	assertLastNote(t, m, "started "+testWorkflowID+" in the background")
}

// /bg with no skill, or with a skill that carries no recipe, is refused with the recipe skills
// named, and nothing reaches the engine.
func TestBgRefusesALineWithoutARecipe(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		line string
		want string
	}{
		{"/bg", "/bg starts a recipe in the background — /bg /<recipe> <text>; the recipes: /audit"},
		{"/bg audit internal/", "/bg starts a recipe in the background — /bg /<recipe> <text>; the recipes: /audit"},
		{"/bg /review the diff", "/review is not a recipe — /bg starts only a recipe in the background; the recipes: /audit"},
		{"/bg /nope", "/nope is not a recipe — /bg starts only a recipe in the background; the recipes: /audit"},
	} {
		eng := &fakeEngine{}
		m := newTestModelEng(t, eng, recipeOpts())
		m = runBgLine(t, m, tc.line)
		if got := eng.launches(); len(got) != 0 {
			t.Errorf("%q: StartRecipe calls = %+v, want none", tc.line, got)
		}
		assertLastNote(t, m, tc.want)
	}
}

// With no recipe in the catalog the refusal says so.
func TestBgRefusalWithNoRecipesSaysNone(t *testing.T) {
	t.Parallel()
	m := newTestModelEng(t, &fakeEngine{}, skillOpts())
	m = runBgLine(t, m, "/bg /review")
	assertLastNote(t, m, "/review is not a recipe — /bg starts only a recipe in the background; the recipes: none")
}

// A recipe whose required input the text leaves unbound is refused by a real engine as
// `missing input: <name>` — never asked, since the conversation may be busy — and nothing starts.
func TestBgMissingInputIsRefusedNotAsked(t *testing.T) {
	t.Parallel()
	home, workspace := t.TempDir(), t.TempDir()
	dir := filepath.Join(home, "skills", "review-tree")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(recipeSkill), 0o644); err != nil {
		t.Fatal(err)
	}
	catalog, err := skills.Load(skills.Sources{Home: home})
	if err != nil {
		t.Fatalf("skills.Load: %v", err)
	}
	// The one turn is never asked for: the launch is refused before any model call.
	srv := stubllm.New(t, stubllm.Script{Model: "test-model", Turns: []stubllm.Turn{{Text: "unused"}}})
	bridge := NewBridge()
	bridge.Bind(newUIHarness())
	eng, err := agent.New(domain.Config{
		Dial:         domain.Dial{Endpoint: srv.URL},
		Model:        "test-model",
		Mode:         domain.ModeAskBefore,
		Events:       bridge.Sink(),
		Approver:     bridge.Approver(),
		Asker:        bridge.Asker(),
		Skills:       catalog,
		Tools:        tools.NewDefaultRegistry(workspace),
		WorkspaceDir: workspace,
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })

	opts := e2eOptions(srv.URL, workspace)
	opts.Skills = catalog
	m := newTestModelEng(t, eng, opts)
	m = runBgLine(t, m, "/bg /review-tree")

	if m.state != stateIdle {
		t.Errorf("state = %v, want idle — no question is put", m.state)
	}
	assertLastNote(t, m, "missing input: scope")
}

// A /bg launch reads the Agent off the loop, so it is latched until its answer folds: a heartbeat
// that observes a new model meanwhile stashes the rebind instead of driving it while the launch reads,
// and the rebind lands at foldBgStarted. The launch Cmd really runs on its own goroutine here, as
// the program runs it, and both sides touch one unguarded binding — so under -race a rebind driven
// during the launch is a reported race, not merely a wrong count.
func TestBgLaunchStashesARebindUntilItLands(t *testing.T) {
	t.Parallel()
	bound := "test-model" // what the engine is bound to: StartRecipe reads it, the rebind writes it
	entered, release := make(chan struct{}), make(chan struct{})
	eng := &fakeEngine{startRecipeFn: func(context.Context, domain.RecipeLaunch) (string, error) {
		entered <- struct{}{}
		model := bound // the launch-time snapshot's read, unordered with the Update loop's writes
		<-release
		if model == "" {
			return "", nil
		}
		return testWorkflowID, nil
	}}
	rb := &fakeRebind{answer: func(model string, window int) (RebindResult, error) {
		bound = model
		return RebindResult{Model: model, ContextWindow: window}, nil
	}}
	opts := recipeOpts()
	serverSeams(&opts).beat = (&fakeHeartbeat{}).beat
	serverSeams(&opts).rebind = rb.rebind
	m := newTestModelEng(t, eng, opts)
	m = foldBeatMsg(t, m, upBeat("test-model", 32768)) // the baseline binding, at idle

	m.input.SetValue("/bg /audit internal/")
	m, cmd := stepCmd(t, m, keyEnter())
	done := make(chan []tea.Msg, 1)
	go func() { done <- cmdMsgs(cmd) }()
	<-entered

	m = foldBeatMsg(t, m, upBeat("new-model", 16384))
	if len(rb.calls) != 1 {
		t.Errorf("rebind calls = %+v, want none driven while the launch reads the engine", rb.calls)
	}
	if m.hb.pendingRebind == nil || m.hb.pendingRebind.model != "new-model" {
		t.Errorf("pendingRebind = %+v, want the observed change stashed for the launch's fold", m.hb.pendingRebind)
	}

	close(release)
	for _, msg := range <-done {
		if started, ok := msg.(bgStartedMsg); ok {
			m = step(t, m, started)
		}
	}
	if len(rb.calls) != 2 || rb.calls[1].model != "new-model" {
		t.Fatalf("rebind calls = %+v, want the stashed change bound once the launch landed", rb.calls)
	}
	if m.holds.has(holdBgLaunch) || m.hb.pendingRebind != nil {
		t.Errorf("latched %v, pending %+v after the launch landed; want both clear", m.holds.has(holdBgLaunch), m.hb.pendingRebind)
	}
	if !slices.Contains(noteTexts(m), "started "+testWorkflowID+" in the background") {
		t.Errorf("notes = %q, want the started note", noteTexts(m))
	}
}

// While a /bg launch is in flight an idle-only command is queued rather than run — a second /bg
// among them — and the queue drains, in order, when the launch lands.
func TestBgLaunchQueuesIdleOnlyCommandsUntilItLands(t *testing.T) {
	t.Parallel()
	eng := &fakeEngine{startRecipeFn: func(context.Context, domain.RecipeLaunch) (string, error) {
		return testWorkflowID, nil
	}}
	m := newTestModelEng(t, eng, recipeOpts())

	m.input.SetValue("/bg /audit a")
	m, first := stepCmd(t, m, keyEnter()) // the launch Cmd is held: the launch is still in flight
	m.input.SetValue("/bg /audit b")
	m, second := stepCmd(t, m, keyEnter())
	m.input.SetValue("/clear")
	m = step(t, m, keyEnter())

	if eng.clearCalls != 0 || len(cmdMsgs(second)) != 0 {
		t.Fatalf("clear calls %d, second launch Cmd %v; want both queued behind the launch", eng.clearCalls, second != nil)
	}
	if got := []string{m.deferredCommands[0].command, m.deferredCommands[1].command}; !reflect.DeepEqual(got, []string{"bg", "clear"}) || len(m.deferredCommands) != 2 {
		t.Fatalf("queued commands = %v, want [bg clear]", got)
	}

	var drained tea.Cmd
	for _, msg := range cmdMsgs(first) {
		if started, ok := msg.(bgStartedMsg); ok {
			m, drained = stepCmd(t, m, started)
		}
	}

	// The queued /bg ran and latched again, so the /clear behind it still waits for that launch.
	if !m.holds.has(holdBgLaunch) || eng.clearCalls != 0 || len(m.deferredCommands) != 1 {
		t.Fatalf("latched %v, clear calls %d, queued %d; want the second /bg launching and /clear still queued",
			m.holds.has(holdBgLaunch), eng.clearCalls, len(m.deferredCommands))
	}
	for _, msg := range cmdMsgs(drained) {
		if started, ok := msg.(bgStartedMsg); ok {
			m = step(t, m, started)
		}
	}
	if m.holds.has(holdBgLaunch) || eng.clearCalls != 1 || len(m.deferredCommands) != 0 {
		t.Errorf("latched %v, clear calls %d, queued %d; want the /clear run once the second launch landed",
			m.holds.has(holdBgLaunch), eng.clearCalls, len(m.deferredCommands))
	}
	if got := eng.launches(); len(got) != 2 || got[1].Text != "b" {
		t.Errorf("StartRecipe calls = %+v, want the queued /bg launched second", got)
	}
}

// runningRecipeModel is runningModel over eng and the recipe catalog: a Turn in flight, with the
// /audit recipe a /bg line can launch.
func runningRecipeModel(t *testing.T, eng *fakeEngine) Model {
	t.Helper()
	m := newTestModelEng(t, eng, recipeOpts())
	m.input.SetValue("open the exchange")
	m, _ = stepCmd(t, m, keyEnter())
	if m.state != stateRunning {
		t.Fatalf("precondition: state = %v, want running", m.state)
	}
	return m
}

// /bg typed while the model works starts its launch at once — no "queued command" row, no
// "— runs at idle" tag on its menu row — and the Turn runs on beside it.
func TestBgWhileTheModelWorksStartsAtOnce(t *testing.T) {
	t.Parallel()
	eng := &fakeEngine{startRecipeFn: func(context.Context, domain.RecipeLaunch) (string, error) {
		return testWorkflowID, nil
	}}
	m := runningRecipeModel(t, eng)

	m = runBgLine(t, m, "/bg /audit internal/")

	if want := []domain.RecipeLaunch{{SkillID: "audit", Text: "internal/", Background: true}}; !reflect.DeepEqual(eng.launches(), want) {
		t.Fatalf("StartRecipe calls = %+v, want %+v", eng.launches(), want)
	}
	if len(m.deferredCommands) != 0 || strings.Contains(plain(m.View()), "queued command") {
		t.Errorf("queued commands = %v; want the /bg run, not queued", commandLines(m))
	}
	if m.state != stateRunning || m.holds.has(holdBgLaunch) {
		t.Errorf("state %v, latched %v; want the Turn still running and the latch released", m.state, m.holds.has(holdBgLaunch))
	}
	assertLastNote(t, m, "started "+testWorkflowID+" in the background")
	for _, item := range commandSuggestions(bgVerb, m.busy(), false) {
		if item.value == bgVerb && item.cells[2] != "" {
			t.Errorf("the /bg row is tagged %q mid-Turn, want no tag", item.cells[2])
		}
	}
}

// While the model works a second /bg still queues behind a launch that holds: the latch is never
// taken twice. The queued /bg waits for the Turn's end too — the drain runs only at idle — and
// launches there.
func TestBgWhileTheModelWorksQueuesBehindAHeldLaunch(t *testing.T) {
	t.Parallel()
	eng := &fakeEngine{startRecipeFn: func(context.Context, domain.RecipeLaunch) (string, error) {
		return testWorkflowID, nil
	}}
	m := runningRecipeModel(t, eng)

	m.input.SetValue("/bg /audit a")
	m, first := stepCmd(t, m, keyEnter()) // the launch Cmd is held: the launch is still in flight
	m = stageRow(t, m, "/bg /audit b")

	if got := commandLines(m); !reflect.DeepEqual(got, []string{"/bg /audit b"}) {
		t.Fatalf("queued commands = %v, want the second /bg queued behind the held launch", got)
	}
	for _, msg := range cmdMsgs(first) {
		if started, ok := msg.(bgStartedMsg); ok {
			m = step(t, m, started)
		}
	}
	if len(m.deferredCommands) != 1 || m.holds.has(holdBgLaunch) {
		t.Fatalf("queued %d, latched %v; want the second /bg still queued while the Turn runs",
			len(m.deferredCommands), m.holds.has(holdBgLaunch))
	}

	m = step(t, m, exchangeDoneMsg{})

	if len(m.deferredCommands) != 0 || !m.holds.has(holdBgLaunch) {
		t.Errorf("queued %d, latched %v; want the second /bg launching at the Turn's end",
			len(m.deferredCommands), m.holds.has(holdBgLaunch))
	}
}

// A /bg typed behind a command already queued mid-Turn queues behind it (ADR 0025 D10, amended
// 2026-09-14): at the Turn's end the /clear runs first, then the /bg launches.
func TestBgWhileTheModelWorksQueuesBehindAQueuedCommand(t *testing.T) {
	t.Parallel()
	eng := &fakeEngine{startRecipeFn: func(context.Context, domain.RecipeLaunch) (string, error) {
		return testWorkflowID, nil
	}}
	m := runningRecipeModel(t, eng)
	m = stageRow(t, m, "/clear")

	m = stageRow(t, m, "/bg /audit a")

	if got := commandLines(m); !reflect.DeepEqual(got, []string{"/clear", "/bg /audit a"}) {
		t.Fatalf("queued commands = %v, want the /bg queued behind the /clear", got)
	}

	m = step(t, m, exchangeDoneMsg{})

	if eng.clearCalls != 1 || !m.holds.has(holdBgLaunch) || len(m.deferredCommands) != 0 {
		t.Errorf("clear calls %d, latched %v, queued %d; want the /clear run and then the /bg launched",
			eng.clearCalls, m.holds.has(holdBgLaunch), len(m.deferredCommands))
	}
}

// A Turn that ends while a mid-Turn /bg launch is still in flight turns its completion flush away
// under the launch's note; the staged row goes out once the launch lands (flushAfterFold).
func TestBgWhileTheModelWorksFlushesStagedRowsOnceTheLaunchLands(t *testing.T) {
	t.Parallel()
	eng := &fakeEngine{startRecipeFn: func(context.Context, domain.RecipeLaunch) (string, error) {
		return testWorkflowID, nil
	}}
	m := runningRecipeModel(t, eng)
	m.input.SetValue("/bg /audit a")
	m, _ = stepCmd(t, m, keyEnter()) // the launch Cmd is held: the launch is still in flight
	m = stageRow(t, m, "and the docs")

	m = step(t, m, exchangeDoneMsg{})

	assertFlushHeld(t, m, "under the launch")
	assertLastNote(t, m, bgLaunchHoldNote)
	if !m.flushPending {
		t.Error("the turned-away flush left no retry pending")
	}

	m = step(t, m, bgStartedMsg{id: testWorkflowID})

	assertFlushed(t, m, "and the docs")
}

// A background workflow that ends while a /bg launch is in flight does not wake the agent beside
// the launch: the wake is held and tried when the launch lands.
func TestBgLaunchHoldsAWakeUntilItLands(t *testing.T) {
	t.Parallel()
	eng := wakingEngine()
	eng.startRecipeFn = func(context.Context, domain.RecipeLaunch) (string, error) { return testWorkflowID, nil }
	m := newTestModelEng(t, eng, recipeOpts())

	m.input.SetValue("/bg /audit a")
	m, _ = stepCmd(t, m, keyEnter())
	m = finishBackground(t, m)

	if eng.wakes() != 0 || !m.wakePending {
		t.Fatalf("Wake calls %d, pending %v; want the wake held while the launch is in flight", eng.wakes(), m.wakePending)
	}

	m = step(t, m, bgStartedMsg{id: testWorkflowID})

	if eng.wakes() != 1 || m.wakePending {
		t.Errorf("Wake calls %d, pending %v; want one wake once the launch landed", eng.wakes(), m.wakePending)
	}
}

// An Exchange that ends while a /bg launch is in flight is not the boundary a stashed rebind waits
// for: finishWorker driving the rebind there would meet the launch-time snapshot still reading the
// Agent. A typed message cannot open such an Exchange — submit refuses it under the launch
// (TestSendDuringBgLaunch) — but a /bg typed while the model works launches beside the worker
// already running, which is the overlap pinned here, with a stub standing in for that worker. The
// stash stands until the launch lands.
func TestBgLaunchKeepsARebindStashedPastAnExchangeEnd(t *testing.T) {
	t.Parallel()
	eng := &fakeEngine{startRecipeFn: func(context.Context, domain.RecipeLaunch) (string, error) {
		return testWorkflowID, nil
	}}
	rb := &fakeRebind{}
	opts := recipeOpts()
	serverSeams(&opts).beat = (&fakeHeartbeat{}).beat
	serverSeams(&opts).rebind = rb.rebind
	m := newTestModelEng(t, eng, opts)
	m = foldBeatMsg(t, m, upBeat("test-model", 32768)) // the baseline binding, at idle

	startStubWorker(t, &m) // the Turn the /bg is typed into
	m.input.SetValue("/bg /audit internal/")
	m, _ = stepCmd(t, m, keyEnter()) // the launch Cmd is held: the launch is still in flight
	if !m.holds.has(holdBgLaunch) {
		t.Fatal("the mid-Turn /bg took no launch hold")
	}
	m = foldBeatMsg(t, m, upBeat("new-model", 16384))
	m = step(t, m, exchangeDoneMsg{})

	if len(rb.calls) != 1 {
		t.Fatalf("rebind calls = %+v, want none driven at the Exchange's end while the launch reads the engine", rb.calls)
	}
	if m.hb.pendingRebind == nil || m.hb.pendingRebind.model != "new-model" {
		t.Fatalf("pendingRebind = %+v, want the observed change still stashed for the launch's fold", m.hb.pendingRebind)
	}

	m = step(t, m, bgStartedMsg{id: testWorkflowID})

	if len(rb.calls) != 2 || rb.calls[1] != (rebindCall{model: "new-model", window: 16384}) {
		t.Errorf("rebind calls = %+v, want the stashed change bound once the launch landed", rb.calls)
	}
	if m.hb.pendingRebind != nil {
		t.Errorf("pendingRebind = %+v after the launch landed, want it cleared by the apply", m.hb.pendingRebind)
	}
}

// A launcher verb's completion is not that boundary either while a /bg launch is in flight. The
// latch refuses /bg while a launcher verb runs (touchesServer), so the overlap is forced here to pin
// the completion fold's release transition (releaseEngine): the stash stands until the launch lands.
func TestBgLaunchKeepsARebindStashedPastAnActuationEnd(t *testing.T) {
	t.Parallel()
	m, rb := wireLauncher(t, newLauncher())
	m, cmd := startLoad(t, m, "alpha")
	m = foldBeatMsg(t, m, upBeat("other-model", 16384))
	m.holds.hold(holdBgLaunch) // a /bg launch reading the engine off the loop

	m, _ = driveActuation(t, m, cmd)

	if len(rb.calls) != 0 {
		t.Fatalf("rebind calls = %+v, want none driven at the completion while the launch reads the engine", rb.calls)
	}
	if want := (rebindIntent{model: "other-model", window: 16384}); m.hb.pendingRebind == nil || !reflect.DeepEqual(*m.hb.pendingRebind, want) {
		t.Fatalf("pendingRebind = %+v, want the observation still stashed (%+v)", m.hb.pendingRebind, want)
	}

	m = step(t, m, bgStartedMsg{id: testWorkflowID})

	if want := []rebindCall{{model: "other-model", window: 16384}}; !reflect.DeepEqual(rb.calls, want) {
		t.Errorf("rebind calls = %+v, want the stashed change bound once the launch landed", rb.calls)
	}
	if m.hb.pendingRebind != nil {
		t.Errorf("pendingRebind = %+v after the launch landed, want it cleared by the apply", m.hb.pendingRebind)
	}
}

// refusingHold is one of the holds under which no Exchange may open (holdsRefusingExchange): how a
// test puts the Model under it, the note a human opener answers with, and whether it also takes the
// Agent (holdsTakingAgent), which queues an idle-only verb before runCommand is reached.
type refusingHold struct {
	name       string
	hold       func(*Model)
	note       string
	takesAgent bool
}

// refusingHolds lists every refusing hold, each forced directly onto the Model: the subject here is
// what the openers ask, not how each hold is taken.
var refusingHolds = []refusingHold{
	{name: "session load", hold: func(m *Model) { m.holds.hold(holdSessionLoad) }, note: sessionLoadHoldNote},
	{name: "bg launch", hold: func(m *Model) { m.holds.hold(holdBgLaunch) }, note: bgLaunchHoldNote, takesAgent: true},
	{name: "git action", hold: func(m *Model) { m.holds.hold(holdGitAction) }, note: gitActionHoldNote, takesAgent: true},
	{
		name: "actuation latch",
		hold: func(m *Model) {
			m.actuation.inFlight, m.actuation.verb, m.actuation.profile = true, verbLoad, "alpha"
		},
		note: "profile load in flight — alpha",
	},
}

// exchangeOpener drives one of the six ways an Exchange opens against a Model the hold has already
// been applied to (or, for the completion flush, is applied to mid-run) and asserts it opened none.
type exchangeOpener struct {
	name string
	run  func(t *testing.T, hold refusingHold)
}

// assertNoWorker fails when the opener started a worker.
func assertNoWorker(t *testing.T, m Model) {
	t.Helper()
	if m.state != stateIdle || m.busy() {
		t.Errorf("state = %v, busy %v; want idle — no Exchange may open under the hold", m.state, m.busy())
	}
}

// underHold is an idle, bound model over eng with hold applied.
func underHold(t *testing.T, eng *fakeEngine, hold refusingHold) Model {
	t.Helper()
	m := newTestModelEng(t, eng, testOpts)
	hold.hold(&m)
	return m
}

// assertVerbRefusedOrQueued fails unless verb, run under hold, started no worker and either answered
// with the hold's note or — under a hold that takes the Agent — was queued for the next idle.
func assertVerbRefusedOrQueued(t *testing.T, hold refusingHold, verb string) {
	t.Helper()
	m := sendLine(t, underHold(t, &fakeEngine{}, hold), verb)

	assertNoWorker(t, m)
	if hold.takesAgent {
		if len(m.deferredCommands) != 1 || m.deferredCommands[0].command != strings.TrimPrefix(verb, "/") {
			t.Errorf("queued commands = %+v, want %s waiting for the hold to land", m.deferredCommands, verb)
		}
		return
	}
	assertLastNote(t, m, hold.note)
}

// The hold rule for opening an Exchange is asked by every opener: under each refusing hold, the
// typed message, the held-queue ⏎, /continue, /compact, the completion flush and the
// background-workflow wake all open no Exchange. The human openers answer with the hold's note (or,
// for an idle-only verb under a hold that takes the Agent, queue the verb); the completion flush
// keeps its rows staged under the note for a retry; the wake waits silently.
func TestEveryExchangeOpenerWaitsOutEveryRefusingHold(t *testing.T) {
	t.Parallel()
	openers := []exchangeOpener{
		{name: "typed message", run: func(t *testing.T, hold refusingHold) {
			m := sendLine(t, underHold(t, &fakeEngine{}, hold), "hello")

			assertNoWorker(t, m)
			if got := m.input.Value(); got != "hello" {
				t.Errorf("input = %q, want the typed line left in the box", got)
			}
			assertLastNote(t, m, hold.note)
		}},
		{name: "held-queue enter", run: func(t *testing.T, hold refusingHold) {
			m := underHold(t, &fakeEngine{}, hold)
			m.pendingInterjections = []queuedInterjection{{raw: "held", input: domain.UserInput{Text: "held"}}}

			m = step(t, m, keyEnter())

			assertNoWorker(t, m)
			if len(m.pendingInterjections) != 1 {
				t.Errorf("%d rows held, want the held row still held", len(m.pendingInterjections))
			}
			assertLastNote(t, m, hold.note)
		}},
		{name: "/continue", run: func(t *testing.T, hold refusingHold) {
			assertVerbRefusedOrQueued(t, hold, "/continue")
		}},
		{name: "/compact", run: func(t *testing.T, hold refusingHold) {
			assertVerbRefusedOrQueued(t, hold, "/compact")
		}},
		{name: "completion flush", run: func(t *testing.T, hold refusingHold) {
			m := newTestModelEng(t, &fakeEngine{}, testOpts)
			startStubWorker(t, &m)
			m = stageRow(t, m, "and the docs")
			hold.hold(&m)

			m = step(t, m, exchangeDoneMsg{})

			assertNoWorker(t, m)
			if len(m.pendingInterjections) != 1 || !m.flushPending {
				t.Errorf("%d rows staged, retry pending %v; want the row staged for a retry",
					len(m.pendingInterjections), m.flushPending)
			}
			assertLastNote(t, m, hold.note)
		}},
		{name: "wake", run: func(t *testing.T, hold refusingHold) {
			eng := wakingEngine()
			m := underHold(t, eng, hold)
			notes := len(noteTexts(m))
			m.wakePending = true

			m = step(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})

			assertNoWorker(t, m)
			if eng.wakes() != 0 || !m.wakePending {
				t.Errorf("Wake calls %d, pending %v; want the wake held", eng.wakes(), m.wakePending)
			}
			if added := noteTexts(m)[notes:]; len(added) != 0 {
				t.Errorf("the held wake said %q, want it to wait silently", added)
			}
		}},
	}
	for _, hold := range refusingHolds {
		for _, opener := range openers {
			t.Run(hold.name+"/"+opener.name, func(t *testing.T) {
				t.Parallel()
				opener.run(t, hold)
			})
		}
	}
}

// A message sent while a /bg launch reads the Agent off the loop opens no Exchange beside it: the line
// stays in the box with the launch's note, and ⏎ once the launch has landed sends it.
func TestSendDuringBgLaunch(t *testing.T) {
	t.Parallel()
	eng := &fakeEngine{startRecipeFn: func(context.Context, domain.RecipeLaunch) (string, error) {
		return testWorkflowID, nil
	}}
	m := newTestModelEng(t, eng, recipeOpts())
	m.input.SetValue("/bg /audit internal/")
	m, _ = stepCmd(t, m, keyEnter()) // the launch Cmd is held: the launch is still in flight
	if !m.holds.has(holdBgLaunch) {
		t.Fatal("/bg took no launch hold")
	}

	m.input.SetValue("hello")
	m = step(t, m, keyEnter())

	if m.state != stateIdle || m.busy() {
		t.Fatalf("state = %v, want idle — no Exchange opened during the launch", m.state)
	}
	if got := m.input.Value(); got != "hello" {
		t.Errorf("input = %q, want the typed line left in the box", got)
	}
	assertLastNote(t, m, bgLaunchHoldNote)

	m = step(t, m, bgStartedMsg{id: testWorkflowID})
	m.input.SetValue("hello")
	m = step(t, m, keyEnter())
	if !m.busy() {
		t.Error("⏎ after the launch landed opened no Exchange")
	}
}
