package tui

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"image/color"
	"reflect"
	"strings"
	"testing"
	"unsafe"

	lipgloss "charm.land/lipgloss/v2"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/scheme"
)

// hexOf renders a resolved colour back as the "#rrggbb" a scheme role is written in, so an
// assertion below reads in the vocabulary of the scheme file rather than in lipgloss' RGBA tuple.
// The 16-bit channels colour.Color reports are premultiplied; every tone in play here is opaque, so
// taking the high byte of each is exact.
func hexOf(c color.Color) string {
	if c == nil {
		return "<none>"
	}
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("#%02x%02x%02x", r>>8, g>>8, b>>8)
}

// TestNewThemeTakesItsColoursFromTheScheme is the wiring guard between a [scheme.Scheme] and the
// styles [newTheme] builds from it. The palette used to be package-level vars this file could not
// mis-address; now every colour travels through a named role, and a crossed wire — `error` reaching
// the selection bar, `mode-auto` reaching the plan marker — would render perfectly and be wrong.
//
// It samples rather than enumerates: one style per SHAPE a role can arrive in (a foreground, a
// background, a border slot, a per-value colour, a raw field), asserted against a scheme whose every
// role carries a DISTINCT value, so a swap between any two of the sampled roles fails here. What
// the SHIPPED scheme puts in those slots is the test below's business, and that scheme's structure
// the scheme package's own TestEmbeddedDarkIsTheCompleteDefault — its hex values are deliberately
// pinned nowhere, so retuning a color is never a test failure.
func TestNewThemeTakesItsColoursFromTheScheme(t *testing.T) {
	t.Parallel()

	// Every role a distinct value, so no assertion below can pass by borrowing another role's tone.
	s := scheme.Scheme{
		UserText: "#010101", Chrome: "#020202", Divider: "#030303", Surface: "#040404",
		Muted: "#050505", MutedBright: "#181818", Error: "#080808",
		Code: "#090909", ToolHeader: "#191919", ModePlan: "#0a0a0a", ModeAskBefore: "#0b0b0b",
		ModeAllowEdits: "#0c0c0c", ModeAuto: "#0d0d0d", Skill: "#0e0e0e", FileRef: "#0f0f0f",
		PromptToggle: "#101010", ToolMarker: "#111111", Gauge: "#121212", Selection: "#131313",
		Spinner1: "#141414", Spinner2: "#151515", Spinner3: "#161616", Spinner4: "#171717",
		ToolLeader: "#1a1a1a", ToolMarkerBright: "#1b1b1b", Warning: "#1c1c1c",
		DiffAddBg: "#1d1d1d", DiffDelBg: "#1e1e1e",
		GaugeSystem: "#1f1f1f", GaugeTools: "#202020",
	}
	th := newTheme(s)

	// The colour loop's stops arrive in a SHAPE of their own — a slice built from four roles at once
	// (buildSpinnerStops), not a style — so the count is asserted before the table indexes into it: a
	// loop wired from three roles would otherwise crash the run instead of failing it.
	if len(th.spinnerStops) != 4 {
		t.Fatalf("the theme carries %d spinner stops; want the scheme's four", len(th.spinnerStops))
	}

	for _, tc := range []struct {
		name string
		got  color.Color
		want string
	}{
		// A foreground role, and a background role.
		{"errorText fg", th.errorText.GetForeground(), s.Error},
		{"selection bg", th.selection.GetBackground(), s.Selection},
		// The status bar's two voices, sampled together: the fault token and the qualifier a rung
		// below it. They stand side by side on the same black field, so a crossed wire would paint
		// a "worth noticing" fact in the alarm tone and turn a qualifier into a failure.
		{"statusError fg", th.statusError.GetForeground(), s.Error},
		{"statusWarning fg", th.statusWarning.GetForeground(), s.Warning},
		{"statusWarning bg", th.statusWarning.GetBackground(), s.Surface},
		// A style carrying two roles at once — an accent on the field it stands on.
		{"skillToken fg", th.skillToken.GetForeground(), s.Skill},
		{"skillToken bg", th.skillToken.GetBackground(), s.Surface},
		{"fileToken fg", th.fileToken.GetForeground(), s.FileRef},
		// A border slot, which lipgloss keeps apart from the foreground.
		{"inputBorder border fg", th.inputBorder.GetBorderTopForeground(), s.Chrome},
		// The roles that are easiest to cross, because their dark values coincide today. They are
		// sampled on the BACKGROUND slot: a diff line's direction is a band under plain-tone text,
		// so a foreground here would be the old contract leaking back (detailStyle).
		{"diffAdded bg", th.diffAdded.GetBackground(), s.DiffAddBg},
		{"diffRemoved bg", th.diffRemoved.GetBackground(), s.DiffDelBg},
		// The tool header's own role and the code role it used to borrow: sampled together, because
		// keeping them apart is the whole reason `tool-header` exists.
		{"toolLabel fg", th.toolLabel.GetForeground(), s.ToolHeader},
		{"toolStar fg", th.toolStar.GetForeground(), s.ToolHeader},
		{"subRail fg", th.subRail.GetForeground(), s.ToolHeader},
		{"mdCode fg", th.mdCode.GetForeground(), s.Code},
		{"gaugeFill fg", th.gaugeFill.GetForeground(), s.Gauge},
		// The side panel's other two shares, which stand beside the gauge's own tone in one bar.
		{"gaugeSystem fg", th.gaugeSystem.GetForeground(), s.GaugeSystem},
		{"gaugeTools fg", th.gaugeTools.GetForeground(), s.GaugeTools},
		{"hairline fg", th.hairline.GetForeground(), s.Divider},
		// The marker role's own two steps — the collapsed slot and the open one. Crossing them
		// would leave an opened block's outcome sitting at the tone of the closed ones around it.
		{"toolMarker fg", th.toolMarker.GetForeground(), s.ToolMarker},
		{"toolMarkerBright fg", th.toolMarkerBright.GetForeground(), s.ToolMarkerBright},
		// The leader's own role, sampled beside the tone it is SEEDED from: a scheme damping the
		// dots must be able to move them without the ▶ they run up to, which is the whole reason
		// `tool-leader` exists as a role of its own rather than as another reader of `muted`.
		{"toolLeader fg", th.toolLeader.GetForeground(), s.ToolLeader},
		// The two steps of one ramp: a collapsed block's text and an open one's. Crossing these
		// would cost the open block the only cue that says it is open.
		{"toolDetail fg", th.toolDetail.GetForeground(), s.Muted},
		{"toolDetailBright fg", th.toolDetailBright.GetForeground(), s.MutedBright},
		{"promptToggle fg", th.promptToggle.GetForeground(), s.PromptToggle},
		{"userBlock fg", th.userBlock.GetForeground(), s.UserText},
		// The run view's header, sampled on BOTH slots: it keeps the prompt block's white and
		// stands on the `surface` field the input box and the status line share. A breadcrumb back
		// on `chrome` is exactly the crossed wire this field exists to keep fixed.
		{"breadcrumb fg", th.breadcrumb.GetForeground(), s.UserText},
		{"breadcrumb bg", th.breadcrumb.GetBackground(), s.Surface},
		// The raw fields the call sites that paint without a style reach for.
		{"raw surface", th.surface, s.Surface},
		{"raw chrome", th.chrome, s.Chrome},
		{"raw muted", th.muted, s.Muted},
		{"raw errorFg", th.errorFg, s.Error},
		// The per-VALUE colour: one rung of the ladder must not answer for another.
		{"modeColor plan", th.modeColor(domain.ModePlan), s.ModePlan},
		{"modeColor ask-before", th.modeColor(domain.ModeAskBefore), s.ModeAskBefore},
		{"modeColor allow-edits", th.modeColor(domain.ModeAllowEdits), s.ModeAllowEdits},
		{"modeColor auto", th.modeColor(domain.ModeAuto), s.ModeAuto},
		{"modeColor off-ladder", th.modeColor(domain.Mode("nonesuch")), s.Muted},
		// The loop's first waypoint: the one role that has to survive a conversion into the blend's
		// own colour space on its way onto the theme, and the ORDER the loop visits its stops in.
		{"first spinner stop", th.spinnerStops[0], s.Spinner1},
	} {
		if got := hexOf(tc.got); got != tc.want {
			t.Errorf("%s = %s; want the scheme's %s", tc.name, got, tc.want)
		}
	}
}

// TestDefaultThemeCarriesTheShippedScheme walks the PRODUCTION path — [scheme.Default] through
// [newTheme] — where the test above walks a synthetic one: the wiring test proves a role reaches
// the style it names, this one proves the slot a human actually looks at is fed by the SHIPPED
// scheme's own value for that role. A newTheme hard-coding a tone, or a Default() handing back a
// zero scheme, fails here.
//
// It asserts against `scheme.Default()` and never against a literal: the schemes stay under
// tuning, so changing a colour must never fail a test (owner call, 2026-08-11). The two things
// that must hold whatever the values are retuned to are asserted as the relations they are — the
// collapsed/open detail contrast step, and a spinner lap with stops in it.
func TestDefaultThemeCarriesTheShippedScheme(t *testing.T) {
	t.Parallel()

	def := scheme.Default()
	th := newTheme(def)

	// The stops arrive as a slice built from four roles at once rather than as a style, so the lap
	// is asserted to exist before the table indexes into it: an empty loop would crash the run
	// instead of failing it.
	if len(th.spinnerStops) == 0 {
		t.Fatal("the theme carries no spinner stops; the colour loop would have nothing to blend")
	}

	for _, tc := range []struct {
		name string
		got  color.Color
		want string
	}{
		{"errorText fg", th.errorText.GetForeground(), def.Error},
		{"selection bg", th.selection.GetBackground(), def.Selection},
		{"mode plan", th.modeColor(domain.ModePlan), def.ModePlan},
		{"mode ask-before", th.modeColor(domain.ModeAskBefore), def.ModeAskBefore},
		{"mode allow-edits", th.modeColor(domain.ModeAllowEdits), def.ModeAllowEdits},
		{"mode auto", th.modeColor(domain.ModeAuto), def.ModeAuto},
		{"raw surface", th.surface, def.Surface},
		{"raw chrome", th.chrome, def.Chrome},
		{"breadcrumb fg", th.breadcrumb.GetForeground(), def.UserText},
		{"breadcrumb bg", th.breadcrumb.GetBackground(), def.Surface},
		// The open-detail tone travels as the `muted-bright` role, sampled here because the pair it
		// forms with `muted` is checked below and a crossed wire would satisfy that check trivially.
		{"toolDetailBright fg", th.toolDetailBright.GetForeground(), def.MutedBright},
		// The one role that has to survive a conversion into the blend's own colour space on its way
		// onto the theme.
		{"first spinner stop", th.spinnerStops[0], def.Spinner1},
	} {
		// A scheme file may write its hex in either case (dark.yaml ships both) while hexOf always
		// renders lower, so the comparison is case-blind: re-casing a value is a retune too.
		if got := hexOf(tc.got); !strings.EqualFold(got, tc.want) {
			t.Errorf("%s = %s; want the default scheme's %s", tc.name, got, tc.want)
		}
	}

	// The collapsed and open detail tones are two steps of one ramp, read against each other — so
	// this holds whatever the scheme retunes them to. Let them meet and the open block loses the
	// only cue that says it is open.
	if hexOf(th.toolDetail.GetForeground()) == hexOf(th.toolDetailBright.GetForeground()) {
		t.Error("the collapsed and open detail tones resolve to the same colour; the contrast step is gone")
	}
}

// The boot seam: [newModel] builds its theme from the palette the binary RESOLVED and handed over
// ([Options.ColorScheme]), rather than from the built-in default. Without this the whole
// `ui.color-scheme` key would resolve correctly at the composition root and change nothing on
// screen.
//
// The second half is the zero value's answer. Every hand-built Options in this package — and any
// future Driver that does not care about colour — leaves the field zero, and the zero Scheme is not
// a palette at all (every role the empty string), so it must resolve to the shipped default rather
// than to a screen with no colours in it.
func TestNewModelTakesItsThemeFromTheWiredScheme(t *testing.T) {
	t.Parallel()

	wired := scheme.Default()
	wired.Error = "#010203"
	m := newModel(context.Background(), &fakeEngine{}, Options{ColorScheme: wired, UI: testUIPrefs}, nil)
	if got := hexOf(m.th.errorFg); got != "#010203" {
		t.Errorf("the model's error tone = %s; want the wired scheme's #010203", got)
	}

	bare := newModel(context.Background(), &fakeEngine{}, Options{UI: testUIPrefs}, nil)
	if got, want := hexOf(bare.th.errorFg), hexOf(newTheme(scheme.Default()).errorFg); got != want {
		t.Errorf("unwired Options gave the error tone %s; want the default scheme's %s", got, want)
	}
}

// What resolving the scheme cost reaches the human: each warning the binary rendered becomes one
// transcript note at construction (ADR 0040 design call 11). The load is forgiving — an unknown
// name, an unreadable file and a bad hex all keep the session running on default colours — so the
// note is the only thing that tells the human their scheme is not the one they are looking at.
//
// They are EPHEMERAL: re-derived from the config and the schemes folder at every launch, so a
// resume must not replay a warning about a file it did not read.
func TestNewModelNotesTheColorSchemeWarnings(t *testing.T) {
	t.Parallel()

	const warning = `color-scheme "mine.yaml": key "error": bad hex "#zz0000" — using default`
	m := newModel(context.Background(), &fakeEngine{},
		Options{ColorSchemeWarnings: []string{warning}, UI: testUIPrefs}, nil)

	if !hasEntry(m, entryNote, warning) {
		t.Errorf("no note carries the colour-scheme warning; entries = %+v", m.transcript.entries)
	}
	for _, e := range m.transcript.entries {
		if e.kind == entryNote && e.text == warning && !e.ephemeral {
			t.Error("the colour-scheme warning is persisted; it is re-derived at every launch")
		}
	}

	clean := newModel(context.Background(), &fakeEngine{}, Options{UI: testUIPrefs}, nil)
	if hasEntry(clean, entryNote, warning) {
		t.Error("a run with no warnings still noted one")
	}
}

// TestSafeGlyphsMeasureAsTheDefaults: every glyph of the font-safe set measures as many cells as
// the default glyph it stands in for, so `ui.glyphs: safe` moves no column anywhere — `►►` is two
// like `⏵⏵`, the live ask pane's `[x]` three like `[✔]`. The sweep reads the struct, so a glyph
// added to the set is measured without this test naming it.
func TestSafeGlyphsMeasureAsTheDefaults(t *testing.T) {
	t.Parallel()

	measure := newTheme(scheme.Default()).measure
	def, safe := reflect.ValueOf(defaultGlyphs), reflect.ValueOf(safeGlyphs)
	for i := range def.NumField() {
		if def.Field(i).Kind() != reflect.String {
			continue
		}
		name := def.Type().Field(i).Name
		d, s := def.Field(i).String(), safe.Field(i).String()
		if s == "" {
			t.Errorf("safeGlyphs.%s is empty; every default glyph needs a safe counterpart", name)
			continue
		}
		if dw, sw := measure.Width(d), measure.Width(s); dw != sw {
			t.Errorf("safeGlyphs.%s = %q measures %d cells; its default %q measures %d", name, s, sw, d, dw)
		}
	}
}

// TestGlyphsForPicksTheConfiguredSet: `safe` selects the font-safe set, and `unicode` and the zero
// value both select the default — the look apogee has always had.
func TestGlyphsForPicksTheConfiguredSet(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		set  domain.GlyphSet
		want glyphSet
	}{
		{domain.GlyphsSafe, safeGlyphs},
		{domain.GlyphsUnicode, defaultGlyphs},
		{"", defaultGlyphs},
	} {
		if got := glyphsFor(tc.set); got != tc.want {
			t.Errorf("glyphsFor(%q) = %+v; want %+v", tc.set, got, tc.want)
		}
	}
	m := newModel(context.Background(), &fakeEngine{}, Options{UI: domain.UIPrefs{Glyphs: domain.GlyphsSafe}}, nil)
	if m.th.glyphs != safeGlyphs {
		t.Errorf("newModel under ui.glyphs: safe seated %+v; want the safe set", m.th.glyphs)
	}
}

// TestSafeGlyphsInTheModeMarkerAndTheAskPane: under `safe` the footer's rungs and the live ask
// pane's ticked row draw their safe shapes; the unticked row is the same `[ ]` in both sets.
func TestSafeGlyphsInTheModeMarkerAndTheAskPane(t *testing.T) {
	t.Parallel()

	th := newTheme(scheme.Default())
	th.glyphs = safeGlyphs
	for mode, want := range map[domain.Mode]string{
		domain.ModePlan:       "□ plan",
		domain.ModeAskBefore:  "○ ask before",
		domain.ModeAllowEdits: "√ allow edits",
		domain.ModeAuto:       "►► auto",
	} {
		if got := modeMarker(th, mode); got != want {
			t.Errorf("modeMarker(safe, %s) = %q; want %q", mode, got, want)
		}
	}
	rows := askChoiceRows(th, []string{"red", "blue"}, true, []bool{true, false})
	if got := rows[0][0]; got != "[x]" {
		t.Errorf("a ticked row under safe leads with %q; want [x], never %s", got, askCheckedMarker)
	}
	if got := rows[1][0]; got != askUncheckedMarker {
		t.Errorf("an unticked row under safe leads with %q; want %q", got, askUncheckedMarker)
	}
}

// glyphFrameModel is a sized model under the glyph set and mode given, its transcript carrying a
// prompt, a read with a dashed leader, a commit whose hidden output folds behind the collapsed
// indicator, and an answer.
func glyphFrameModel(t *testing.T, set domain.GlyphSet, mode domain.Mode) Model {
	t.Helper()
	opts := testOpts
	opts.Mode = mode
	opts.UI.Glyphs = set
	m := newTestModelEng(t, &fakeEngine{}, opts)
	m.transcript.addUser("read main.go", nil)
	m.transcript.apply(domain.TokenEvent{Text: "Let me read it."})
	m.transcript.apply(domain.ToolCallEvent{Call: domain.ToolCall{
		ID: "c1", Tool: "read_file", Arguments: []byte(`{"path":"main.go"}`)}})
	m.transcript.apply(domain.ToolResultEvent{Result: domain.ToolResult{CallID: "c1",
		Content: "[File: main.go, 1 lines total, showing lines 1-1]\npackage main",
		Summary: domain.ReadSpan{Start: 1, End: 1, Total: 1}}})
	m.transcript.apply(domain.ToolCallEvent{Call: domain.ToolCall{
		ID: "c2", Tool: "git_commit", Arguments: []byte(`{"message":"a commit"}`)}})
	m.transcript.apply(domain.ToolResultEvent{Result: domain.ToolResult{CallID: "c2", Content: "1\n2\n3"}})
	m.transcript.apply(domain.MessageEvent{EventBase: domain.EventBase{Turn: 1}, Text: "It is a Go file."})
	m.settle()
	return m
}

// TestSafeGlyphFrameDrawsNoUnicodeMarks: a whole running frame under `ui.glyphs: safe` — the
// transcript, the spinner, the status line and the footer — draws none of the default marks and no
// braille cell, and carries the safe leader and rung in their place.
func TestSafeGlyphFrameDrawsNoUnicodeMarks(t *testing.T) {
	t.Parallel()

	m := glyphFrameModel(t, domain.GlyphsSafe, domain.ModeAllowEdits)
	m.worker.start(func(error) {}, nil)
	m.state = stateRunning
	m.settle()
	frame := plain(m.View())

	for _, mark := range []string{"╌", "✦", "❯", "⧖", "▤", "✓", "▶", "⊞", "◐", "⏵", "⟳", "⑂", "✗"} {
		if strings.Contains(frame, mark) {
			t.Errorf("the safe frame draws %q:\n%s", mark, frame)
		}
	}
	for _, r := range frame {
		if r >= 0x2800 && r <= 0x28FF {
			t.Errorf("the safe frame draws the braille cell %q:\n%s", r, frame)
			break
		}
	}
	for _, want := range []string{"·", "►", "♦ Read 1 file", "› read main.go", "√ allow edits"} {
		if !strings.Contains(frame, want) {
			t.Errorf("the safe frame carries no %q:\n%s", want, frame)
		}
	}
	if strings.Contains(frame, "✔ allow edits") {
		t.Errorf("the safe footer still reads ✔ allow edits:\n%s", frame)
	}
}

// TestUnicodeGlyphFrameIsTheDefaultLook: `ui.glyphs: unicode` is the look apogee has always drawn —
// byte for byte the frame of a model whose Options never named the key.
func TestUnicodeGlyphFrameIsTheDefaultLook(t *testing.T) {
	t.Parallel()

	unicode := glyphFrameModel(t, domain.GlyphsUnicode, domain.ModeAllowEdits).View()
	unset := glyphFrameModel(t, "", domain.ModeAllowEdits).View()
	if unicode.Content != unset.Content {
		t.Errorf("the unicode frame differs from the default one:\n--- unicode ---\n%s\n--- default ---\n%s",
			unicode.Content, unset.Content)
	}
	frame := plain(unicode)
	for _, want := range []string{"╌", "✦ Read 1 file", "▶", "❯ read main.go", "✔ allow edits"} {
		if !strings.Contains(frame, want) {
			t.Errorf("the unicode frame carries no %q:\n%s", want, frame)
		}
	}
}

// TestThemeHeaderFitsInAKilobyte pins the by-value half of [theme] small. The theme rides on the
// value-copied Model (ADR 0011), so every byte of it is copied on every Update; the styles — some
// fifty lipgloss.Styles, tens of kilobytes between them — sit behind the one shared [themeStyles]
// pointer for exactly that reason. A Style added to theme itself instead of to themeStyles lands
// here, as does any other large field the header should not be holding by value.
func TestThemeHeaderFitsInAKilobyte(t *testing.T) {
	t.Parallel()

	if size := unsafe.Sizeof(theme{}); size >= 1<<10 {
		t.Errorf("theme is %d bytes by value, at or over 1 KiB: a large field belongs behind the shared "+
			"themeStyles pointer (styles) or a pointer of its own", size)
	}
	style := reflect.TypeOf(lipgloss.Style{})
	header := reflect.TypeOf(theme{})
	for i := 0; i < header.NumField(); i++ {
		if f := header.Field(i); f.Type == style {
			t.Errorf("theme.%s is a lipgloss.Style held by value; every style lives in themeStyles", f.Name)
		}
	}
	styles := reflect.TypeOf(themeStyles{})
	for i := 0; i < styles.NumField(); i++ {
		if f := styles.Field(i); f.Type != style {
			t.Errorf("themeStyles.%s is a %s; themeStyles holds lipgloss.Styles and nothing else — the "+
				"facts that move at runtime belong on the by-value header", f.Name, f.Type)
		}
	}
}

// TestThemeStylesAreWrittenOnlyByNewTheme is the guard on the sharing [themeStyles] relies on. Every
// copy of a theme — and of the Model holding one — shares ONE themeStyles, so a write through any
// copy would repaint every other copy too: a discarded Update's Model, a test's "before" snapshot,
// the run view's restored frame. So no non-test file may assign a style field, take a style's
// address, overwrite the struct through its pointer, or build a themeStyles anywhere but in
// [newTheme]; a scheme switch replaces the whole theme instead (applyColorScheme). The scan is by
// field NAME, so a field of another type that comes to share a style's name and is assigned would
// be reported too — rename one of the two.
func TestThemeStylesAreWrittenOnlyByNewTheme(t *testing.T) {
	t.Parallel()

	fields := themeStyleFields()
	if !fields["toolLabel"] {
		t.Fatal("the style set lacks \"toolLabel\" — the reflection over themeStyles read nothing")
	}
	fset := token.NewFileSet()
	for _, path := range packageGoFiles(t, false) {
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, finding := range themeStyleWrites(fset, file, fields) {
			t.Error(finding)
		}
	}
}

// ...and the detector proven on a fixture rather than assumed: an assignment, an address taken, an
// overwrite through the pointer and a literal outside newTheme are each reported at their line, while
// newTheme's own literal, a read, and a copy re-seated on a new pointer are not.
func TestThemeStylesAreWrittenOnlyByNewThemeBites(t *testing.T) {
	t.Parallel()

	const fixture = `package tui

func newTheme() theme {
	return theme{themeStyles: &themeStyles{toolLabel: style()}}
}

func repaint(th theme, other theme) string {
	th.toolLabel = th.toolLabel.Bold(true)
	p := &th.toolLabel
	*th.themeStyles = themeStyles{}
	th.themeStyles = other.themeStyles
	_ = p
	return th.toolLabel.Render("x")
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "fixture.go", fixture, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse fixture: %v", err)
	}

	got := themeStyleWrites(fset, file, map[string]bool{"toolLabel": true})

	want := []string{
		"fixture.go:8: assigns the theme style toolLabel — the styles are shared by every copy of the theme and written only by newTheme",
		"fixture.go:9: takes the address of the theme style toolLabel — the styles are shared by every copy of the theme and written only by newTheme",
		"fixture.go:10: overwrites the shared themeStyles through its pointer — the styles are shared by every copy of the theme and written only by newTheme",
		"fixture.go:10: builds a themeStyles outside newTheme — the styles are shared by every copy of the theme and written only by newTheme",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("detector findings differ\n got:\n  %s\nwant:\n  %s",
			strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// themeStyleFields is the name of every field [themeStyles] declares — the set the guard above
// scans for, derived from the type so a style added later is guarded without a list to keep.
func themeStyleFields() map[string]bool {
	fields := map[string]bool{}
	styles := reflect.TypeOf(themeStyles{})
	for i := 0; i < styles.NumField(); i++ {
		fields[styles.Field(i).Name] = true
	}
	return fields
}

// themeStyleWrites reports every site in file, outside a top-level newTheme, that writes a theme
// style: an assignment to a field named in fields, the address of one taken, an assignment through
// the themeStyles pointer itself, or a themeStyles literal built. Re-seating a copy's pointer
// (`th.themeStyles = …`) is not a write through it and is not reported.
func themeStyleWrites(fset *token.FileSet, file *ast.File, fields map[string]bool) []string {
	var found []string
	report := func(n ast.Node, what string) {
		found = append(found, fmt.Sprintf("%s:%d: %s — the styles are shared by every copy of the theme "+
			"and written only by newTheme", fset.Position(n.Pos()).Filename, fset.Position(n.Pos()).Line, what))
	}
	styleField := func(e ast.Expr) (string, bool) {
		sel, ok := ast.Unparen(e).(*ast.SelectorExpr)
		if !ok || !fields[sel.Sel.Name] {
			return "", false
		}
		return sel.Sel.Name, true
	}
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == "newTheme" {
			continue
		}
		ast.Inspect(decl, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.AssignStmt:
				for _, lhs := range n.Lhs {
					if name, ok := styleField(lhs); ok {
						report(lhs, "assigns the theme style "+name)
					}
					if star, ok := ast.Unparen(lhs).(*ast.StarExpr); ok {
						if sel, ok := ast.Unparen(star.X).(*ast.SelectorExpr); ok && sel.Sel.Name == "themeStyles" {
							report(lhs, "overwrites the shared themeStyles through its pointer")
						}
					}
				}
			case *ast.UnaryExpr:
				if name, ok := styleField(n.X); ok && n.Op == token.AND {
					report(n, "takes the address of the theme style "+name)
				}
			case *ast.CompositeLit:
				if id, ok := n.Type.(*ast.Ident); ok && id.Name == "themeStyles" {
					report(n, "builds a themeStyles outside newTheme")
				}
			}
			return true
		})
	}
	return found
}

// TestSchemeSwitchLeavesAnEarlierCopysStylesAlone is the other half of the sharing contract: since
// the styles are never written, a scheme switch has to arrive as a whole NEW themeStyles, so a copy
// of the Model taken before the switch keeps painting in the scheme it was taken under. A switch
// that wrote the new styles through the shared pointer would repaint the earlier copy as well.
func TestSchemeSwitchLeavesAnEarlierCopysStylesAlone(t *testing.T) {
	t.Parallel()

	opts := colorSchemeOpts(&settingsWriteLog{}, []string{"dark", "light"}, func(string) (scheme.Scheme, []string) {
		return stubScheme("#123456"), nil
	}, nil)
	before := newTestModelEng(t, &fakeEngine{}, opts)
	was := hexOf(before.th.errorText.GetForeground())
	if was == "#123456" {
		t.Fatalf("the starting scheme's error tone is already %s; the switch below could not be told apart", was)
	}

	after, _ := runColorSchemeLine(t, before, "/color-scheme light")

	if got := hexOf(after.th.errorText.GetForeground()); got != "#123456" {
		t.Fatalf("the switched copy's error style = %s, want the new scheme's #123456 — the switch did not land", got)
	}
	if got := hexOf(before.th.errorText.GetForeground()); got != was {
		t.Errorf("the copy taken before the switch now paints its error style %s, want %s — the switch wrote "+
			"through the styles every copy shares", got, was)
	}
	if before.th.themeStyles == after.th.themeStyles {
		t.Error("the switched copy still shares the earlier copy's themeStyles; a switch builds a new one")
	}
}

// TestSpanPainterMatchesLipgloss proves the span painter's one promise (spanPainter): every role
// toolSpans holds paints any text byte-identically to that role's own lipgloss.Style.Render, in every
// shipped scheme — on the single tab-free line it paints itself and on the tabs, newlines and line
// endings it hands back to lipgloss alike. Two styles that are not bare ride along to prove the
// other half: one that lays out and one that styles its spaces apart, neither of which may take the
// fast path at all.
func TestSpanPainterMatchesLipgloss(t *testing.T) {
	t.Parallel()

	padded := lipgloss.NewStyle().Foreground(lipgloss.Color("#123456")).Width(12)
	underlined := lipgloss.NewStyle().Underline(true)
	corpus := []string{
		"", "main.go", " leading and trailing ", "internal/tui/render.go:42",
		"a\ttab", "\t", "two\nlines", "trailing newline\n", "crlf\r\nline", "lone\rreturn",
		"\x1b[1mbold\x1b[m inside", "\x1b[38;2;1;2;3mcoloured",
		"宽字符 wide", "❤️ vs16", "️ leading vs16", "✓ ╌ ✦ ▶ ▼", "· middle dot",
	}

	for _, name := range scheme.Discover("") {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s, warnings := scheme.Resolve(name, "")
			if len(warnings) > 0 {
				t.Fatalf("shipped scheme %q resolved with warnings: %v", name, warnings)
			}
			th := newTheme(s)
			roles := []struct {
				name   string
				span   spanPainter
				style  lipgloss.Style
				isBare bool
			}{
				{"toolStar", th.spans.toolStar, th.toolStar, true},
				{"toolLabel", th.spans.toolLabel, th.toolLabel, true},
				{"toolHeader", th.spans.toolHeader, th.toolHeader, true},
				{"toolIndicator", th.spans.toolIndicator, th.toolIndicator, true},
				{"toolLeader", th.spans.toolLeader, th.toolLeader, true},
				{"toolMarker", th.spans.toolMarker, th.toolMarker, true},
				{"toolMarkerBright", th.spans.toolMarkerBright, th.toolMarkerBright, true},
				{"toolDetail", th.spans.toolDetail, th.toolDetail, true},
				{"toolDetailBright", th.spans.toolDetailBright, th.toolDetailBright, true},
				{"subRail", th.spans.subRail, th.subRail, true},
				{"errorText", th.spans.errorText, th.errorText, true},
				{"successMark", th.spans.successMark, th.successMark, true},
				{"a style that lays out", newSpanPainter(padded), padded, false},
				{"a style that styles spaces apart", newSpanPainter(underlined), underlined, false},
			}
			const notRoles = 2
			if got, want := len(roles)-notRoles, reflect.TypeOf(toolSpans{}).NumField(); got != want {
				t.Fatalf("the table proves %d roles, toolSpans holds %d — a role is left unproven", got, want)
			}

			for _, role := range roles {
				if role.span.bare != role.isBare {
					t.Errorf("%s: bare = %t, want %t — a role that is not bare pays the whole lipgloss "+
						"pipeline on every span, and one that is wrongly bare paints the wrong bytes",
						role.name, role.span.bare, role.isBare)
				}
				for _, text := range corpus {
					if got, want := role.span.Render(text), role.style.Render(text); got != want {
						t.Errorf("%s: Render(%q) = %q, lipgloss paints %q", role.name, text, got, want)
					}
				}
			}
		})
	}
}
