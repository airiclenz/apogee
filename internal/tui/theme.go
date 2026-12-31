package tui

import (
	"image/color"
	"strings"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	colorful "github.com/lucasb-eyer/go-colorful"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/scheme"
)

// ----------------------------------------------------------------------------
// The theme (P2.7 — TUI presentation pass)
// ----------------------------------------------------------------------------
//
// theme is the single place the look-and-feel lives: the palette, the marker glyphs, and the
// reusable lipgloss styles every renderer draws with — including spinnerBase, the field the
// status-line spinner paints on (its frames and their timing live with the animation, in
// spinner.go). It is built in newModel, stored as a Model value field, and rebuilt whole whenever the
// colour scheme changes under it (ADR 0040 — settingsApplyLocal). A lipgloss.Style
// holds no self-referential no-copy type (it is value-copy by design — its whole API returns new
// Styles), so a theme of Styles is safe inside the value-copied Model (ADR 0011;
// TestModelNoBuilderByValue guards the strings.Builder case structurally). The styles sit behind
// one shared pointer every copy reads and none writes ([themeStyles]), so a copy of the theme costs
// its small header rather than every Style it paints with.

// The palette is no longer written here: every colour a style takes comes from the active
// [scheme.Scheme] handed to [newTheme], one hex value per semantic role (ADR 0040). Colours stay hex
// so lipgloss maps them to the terminal's profile, and the two "dark gray" roles of the shipped dark
// scheme (the user block's background and the chrome's borders) still share one tone — `chrome` —
// matching the layout sketch (layout.md).

// The fixed marker glyphs — the ones the theme's glyph set does not carry (glyphSet holds the
// assistant ✦, the user ❯ and the other drawn marks). Tool detail hangs off a tree branch (┝ for
// an interior line, ┕ for the last), and a menu-style popup row that is NOT the selected one leads
// with ·, the user glyph's quiet counterpart. A sub-agent (Depth > 0) block is framed by a vertical rail (│ per nesting level), opened by the
// delegation's own ┌─┶ header row and parted from the next row of its group by a lone ┊
// (docs/layout/tool-layout.md, "Grouped Sub-agents") — that frame is the whole of what announces a
// descent, at every depth and on the live path as well as the committed one.
const (
	glyphBranch         = "┝"
	glyphBranchLast     = "┕"
	glyphMenuUnselected = "·" // U+00B7 MIDDLE DOT — an unselected row of a menu-style popup (popupSpec.menuRows): the user glyph's counterpart (glyphSet.user), deliberately NOT glyphBullet's "•", because a menu row is an option waiting to be pointed at rather than an item of a list
	glyphSubRail        = "│"
	glyphMemberGutter   = "│" // U+2502 LIGHT VERTICAL — the gutter continuing an EXPANDED group member's rows under its ┝ (memberGutter, render.go). Its shape is glyphSubRail's and deliberately NOT shared with it: the member gutter is painted in the detail tone and the sub-agent rail in the label gold (design call 8), so an open member nested inside a run cannot be read as a frame of the run.
	glyphRailCorner     = "┌" // U+250C LIGHT DOWN AND RIGHT — the corner a delegation's header row opened its frame with, at the very left of the row, before ADR 0063 left a run the collapsed row and its view (subAgentOpenMarker, docs/layout/tool-layout.md "Grouped Sub-agents"). It is the one cell of that marker painted in the rail's gold, because it IS the rail's top end (design call 2 of docs/plans/archived/"2026-08-11 - 01")
	glyphRailTee        = "┶" // U+2536 LIGHT UP AND HORIZONTAL AND HEAVY LEFT — where the frame's arm meets the delegation's own branch on that header row. It stands in the row's detail tone with the ─ beside it, not in the rail's gold: it is this row's branch marker, the ┝/┕ of a member that happens to be open (design call 2)
	glyphRailClose      = "┊" // U+250A BOX DRAWINGS LIGHT QUADRUPLE DASH VERTICAL — the lone line closing a group member's span where the next row of its group follows it (no DELEGATION opens a span in place since ADR 0063; a grouped skill fetch expands INLINE and does), in the rail's gold (railJoin; a group's last member and a lone run show none). Its dashes are the point: the frame stops rather than continuing, which is what a solid │ under the last row of a span would say
	glyphBullet         = "•" // a markdown bullet-list item (- / * / +)
	glyphPadAbove       = "▄" // U+2584 LOWER HALF BLOCK — one cell of the half row opening a sent prompt block (renderUserBlock): its lower half in the block's own gray, so the field reads half a row taller above its first line
	glyphPadBelow       = "▀" // U+2580 UPPER HALF BLOCK — one cell of the half row closing a sent prompt block, glyphPadAbove's mirror under its last line
	glyphCursorMark     = "▌" // U+258C LEFT HALF BLOCK — the cell navigation mode's cursor row leads with (markCursorRow): column 0 of a transcript row, the gutter cell right of the side panel's │. It marks the row by shape as well as by the selection tone, so a terminal that paints no colour still shows where the cursor stands (ADR 0111 D6, ADR 0052 D4); a half block, so fixed like the two above
	glyphTableRule      = "─" // one cell of a markdown table's horizontal rule — under the header row and between adjacent body rows alike (mdtable.go)
	glyphTableColumn    = "│" // U+2502 LIGHT VERTICAL — the rule between two markdown table columns (mdtable.go); one cell wide in either width method, which is what lets tableDividerWidth be a constant (TestTableDividerHoldsOneColumn). Its shape is glyphSubRail's and glyphScrollTrack's but deliberately NOT shared with either: a column boundary, a sub-agent rail and a scroll-bar track are three elements that move independently.
	glyphTableCross     = "┼" // U+253C LIGHT VERTICAL AND HORIZONTAL — where a horizontal rule crosses a column divider (mdtable.go); one cell wide in either method, like the divider it crosses
)

// The state indicator a tool block wears — at the right edge of a leader row, past the outcome
// slot, and after the label on the header of the targetless shape, which paints no leader row —
// and its one purpose: saying which of the two states the block is in, and, by being
// there at all, that the block is a click target (layout.md, "Collapsed and expanded blocks"). A
// block with nothing to reveal wears neither. The shape is the ▶/▼ pair of the owner's sketch
// (docs/layout/tool-layout.md), full-size rather than the small ▸/▾ these used to be: the indicator
// is the transcript's one affordance and it reads at a glance. The collapsed ▶ rides the theme's
// glyph set (glyphSet.collapsed); the expanded ▼ is fixed here. The auto mode's doubled "⏵⏵"
// (glyphSet.modeAuto) is a different element in a different place and the two are deliberately
// not shared.
const glyphExpanded = "▼" // U+25BC BLACK DOWN-POINTING TRIANGLE — this block is expanded: a click closes it

// The transcript scroll bar's two glyphs (renderScrollbar). They are one axis drawn in two
// weights — the thumb is the heavy stroke, the track the light one — so the bar reads as a single
// centered line that only thickens where the view sits, rather than as a block sliding over a
// hairline. Both are one terminal cell wide in either width method, which is what lets the gutter
// stay one column (scrollbarWidth); TestPaintedScrollbarHoldsOneColumn pins that against a really-
// painted frame. The track's shape is glyphSubRail's but deliberately not shared with it: the
// sub-agent rail is a different element and the two move independently.
const (
	glyphScrollThumb = "┃" // U+2503 HEAVY VERTICAL — the thumb, the position marker
	glyphScrollTrack = "│" // U+2502 LIGHT VERTICAL — the groove behind it
)

// glyphSet is the drawn marker glyphs a theme carries (theme.glyphs): the marks whose shape a
// terminal font may not hold, read by every renderer off the theme it was handed rather than off a
// package constant, so one place decides which spelling the frame paints. newTheme seats
// defaultGlyphs; nothing else about the set is decided per scheme. Every field is a plain string,
// so the theme stays copy-safe (ADR 0011).
//
// Two sets exist, picked by `ui.glyphs` (domain.GlyphSet, glyphsFor): defaultGlyphs and safeGlyphs,
// the font-safe spelling for a terminal whose font lacks some of the default shapes. newModel and
// the live apply (settingsApplyLocal) seat the configured set over newTheme's default, and a
// scheme switch carries it across its rebuild (applyColorScheme). Each safe glyph measures as many
// cells as its default counterpart, so switching sets moves no column.
//
// What stays OUT of the set is as deliberate as what is in it: the tree branches, rails, table
// rules, half blocks and the expanded ▼ are fixed constants above — as are the side panel's │
// separator (sidePanelSeparator) and the gauges' block cells (paintGaugeBar), the shapes
// `ui.glyphs` documents as keeping their form in both sets — a glyph composed into another constant
// (memberGutter, subAgentOpenMarker, tableDivider) stays with that constant, and the task-list and
// recorded-exchange checkboxes (askCheckedMarker/askUncheckedMarker) are model-facing and persisted,
// so they never follow the display set.
type glyphSet struct {
	assistant string // the assistant and tool-header star. A tool block still holding an open call BLINKS it — half a second showing, half a second a bare cell that holds the column (layout.md, "The live star"; blockState.star); also the footer's segment separator
	leaderDot string // one cell of the dashed leader a tool row runs from its target to its outcome slot (toolleader.go, leaderRowIn), painted in the `tool-leader` role. Deliberately one glyph per cell, so the run's length IS its cell count
	user      string // leads the user prompt, and the selected row of a menu-style popup
	waiting   string // a side-panel sub-agent row whose run waits on an approval, showing or queued (ADR 0111 decision 11), in place of its phase glyph and in the `warning` role (panelWaiting)
	done      string // a FINISHED delegation's mark, after its name on the row and before the leaders, in the scheme's `success` green (theme.successMark, design call 6). A failed run wears no glyph at all: its red outcome slot is the whole of the failure marking (summaryStyle)
	skill     string // marks a skill: the "/" menu's skill rows (the sent block marks its own by colouring the token, not by badging it)
	presented string // leads a presented document — deliberately NOT the assistant star: a deliverable is not a tool call
	interject string // leads an interjection — waiting as a staged row, then delivered as a transcript block (ADR 0025)
	collapsed string // the state indicator of a COLLAPSED block: a click opens it (stateIndicator; glyphExpanded is its fixed twin)

	// The side panel's own marks (sidepanel.go, docs/layout/side-panel-layout.md). A section's
	// header row leads with its pin glyph: panelOpen while the section is `auto`, panelPinned while
	// it is `pinned`. A task row leads with panelCurrent when it is the current task and panelOpen
	// while it is merely unfinished; a sub-agent row leads with panelOpen while it is queued and
	// wears panelCurrent in its body indent while Run view shows it; and a changed-file row carries
	// panelDelegated when a sub-agent wrote the file. A finished row reuses done and failure, and a
	// running delegation the status line's spinner frame, so the panel speaks the frame's one
	// vocabulary for those.
	panelPinned    string // a pinned section's header pin
	panelOpen      string // an auto section's header pin, an unfinished task, or a delegation still queued
	panelCurrent   string // the current task, and the sub-agent row Run view shows
	panelDelegated string // a changed file a sub-agent wrote

	// The autonomy-mode glyphs, one per rung of the ladder (modeSymbol). They lead the footer's mode
	// marker in the mode's OWN colour — the glyph and the word are one styled run, not a coloured
	// badge beside a label — so the rung reads at a glance from the shape before the word is read.
	// Each is one terminal cell wide except auto's, which is deliberately two: auto is the one rung
	// that acts without asking, and the doubled chevron is what "running ahead" looks like.
	modePlan       string // plan — an outline, nothing filled in yet
	modeAskBefore  string // ask before — the barred circle of a held action
	modeAllowEdits string // allow edits — edits pass
	modeAuto       string // auto — fast-forward, no gate

	// The /sessions row tags (sessionRowCells). Each is one terminal cell wide in EITHER width
	// method — it carries no variation selector, so the two measures agree about it (ADR 0030) —
	// which is what keeps a tagged row costing the title column exactly what it looks like it
	// costs, whatever measure the painter is on.
	scheduleTag string // leads the tag of a record that is one Firing of a Schedule (ADR 0033): a circling arrow, for the standing instruction that will run again
	forkTag     string // leads the tag of a record cut from another by /fork (Meta.ParentID set): a branching line, for the history the two records share up to the point they part

	failure    string // leads a /settings row's refusal note (settingsNote), one cell like the "·" every other note leads with (settingsNoteMarkerCells)
	askChecked string // a ticked option of the LIVE multi-select ask pane (askChoiceRows), the same width as askUncheckedMarker so ticking a row moves nothing

	// The footer's git segment marks (gitFooterSpans): each follows its count — `5Δ` changed paths,
	// `0↓` commits behind the upstream, `4↑` ahead of it. The safe set keeps the same three shapes
	// (a ratified call of the footer-git-status plan), so the segment reads one way under either set.
	gitDirty  string
	gitBehind string
	gitAhead  string

	// asciiSpinner turns the status-line spinner into safeSpinnerFrames under EVERY style
	// (spinnerAnim.view): the braille block the styles draw is the shape a thin font lacks first.
	asciiSpinner bool
}

// defaultGlyphs is the `ui.glyphs: unicode` set every theme starts with: the shapes the layout
// specs draw.
var defaultGlyphs = glyphSet{
	assistant:      "✦",
	leaderDot:      "╌", // U+254C BOX DRAWINGS LIGHT DOUBLE DASH HORIZONTAL
	user:           "❯",
	waiting:        "◷", // U+25F7 WHITE CIRCLE WITH UPPER RIGHT QUADRANT
	done:           "✓", // U+2713 CHECK MARK
	skill:          "✦",
	presented:      "▤",
	interject:      "⧖",
	collapsed:      "▶", // U+25B6 BLACK RIGHT-POINTING TRIANGLE
	panelPinned:    "●", // U+25CF BLACK CIRCLE
	panelOpen:      "○", // U+25CB WHITE CIRCLE
	panelCurrent:   "▸", // U+25B8 BLACK RIGHT-POINTING SMALL TRIANGLE
	panelDelegated: "↳", // U+21B3 DOWNWARDS ARROW WITH TIP RIGHTWARDS
	modePlan:       "⊞",
	modeAskBefore:  "◐",
	modeAllowEdits: "✔",
	modeAuto:       "⏵⏵",
	scheduleTag:    "⟳",
	forkTag:        "⑂",
	failure:        "✗",
	askChecked:     askCheckedMarker,
	gitDirty:       "Δ",
	gitBehind:      "↓",
	gitAhead:       "↑",
}

// safeGlyphs is the font-safe set `ui.glyphs: safe` selects: a shape nearly every terminal font
// carries in place of each default one, at the same cell width (TestSafeGlyphsMeasureAsTheDefaults).
// The task-list and recorded-exchange checkboxes are not in any set (glyphSet), so they keep [✔].
var safeGlyphs = glyphSet{
	assistant:      "♦",
	leaderDot:      "·", // U+00B7 MIDDLE DOT
	user:           "›",
	waiting:        "?",
	done:           "√",
	skill:          "♦",
	presented:      "≡",
	interject:      "»",
	collapsed:      "►", // U+25BA BLACK RIGHT-POINTING POINTER
	panelPinned:    "•", // U+2022 BULLET
	panelOpen:      "○", // the safe ask-before rung's circle, which every font carries
	panelCurrent:   ">",
	panelDelegated: "»",
	modePlan:       "□",
	modeAskBefore:  "○",
	modeAllowEdits: "√",
	modeAuto:       "►►",
	scheduleTag:    "@",
	forkTag:        "+",
	failure:        "x",
	askChecked:     "[x]",
	gitDirty:       "Δ",
	gitBehind:      "↓",
	gitAhead:       "↑",
	asciiSpinner:   true,
}

// glyphsFor is the set a `ui.glyphs` value draws with: safeGlyphs for safe, defaultGlyphs for
// unicode and for "" (an Options block assembled without the key reads as the default, as
// domain.ParseGlyphSet reads it).
func glyphsFor(set domain.GlyphSet) glyphSet {
	if set == domain.GlyphsSafe {
		return safeGlyphs
	}
	return defaultGlyphs
}

// bodyIndent is the column every transcript block's body text starts in, as a blank prefix: a
// marker ("✦ " / "❯ " — the glyph plus its trailing space) is exactly this wide, and a wrapped
// line hangs under it (hangingPrefixes). The status line indents by it so the spinner and the
// activity phrase sit in the same column as the text above them (layout.md), rather than flush
// left against the marker column. TestStatusLineAlignsWithTranscriptText pins the two together
// against a really-rendered block, so a change to the marker or the hanging indent fails there.
const bodyIndent = "  "

// bodyRightGutter is bodyIndent's mirror on the right: the columns the transcript body leaves
// free at its right edge, so wrapped text breaks short of whatever sits beside it instead of
// running up against it. While the scroll bar is enabled (`ui.show-scrollbar`, default on) its
// column is reserved unconditionally (scrollbarWidth) and the bar paints inside it only while
// there is something to scroll, so the gutter is a constant rather than a function of whether the
// bar is currently drawn: a wrap width that changed when the bar appeared would re-wrap the whole
// visible transcript mid-run. That leaves one free column between the text and a painted bar, and
// two to the window edge while the gutter is blank. Turning the setting off removes the column and
// the bar together — the body takes the column and this gutter still holds it off the window edge
// — which does re-wrap mid-run, but only where the human asked for it: /settings applies the key to
// the running session (ADR 0037) and lays the frame out again from there (settingsApplyLocal), while
// the config file is read at start-up. One deliberate re-wrap, never an incidental one.
// TestTranscriptBodyLeavesRightGutter pins the shown state against a really-composed View and
// TestHiddenScrollbarYieldsTheColumn the hidden one.
const bodyRightGutter = 1

// theme bundles the reusable styles. They are intentionally spare — a few colour and weight
// cues — so the transcript stays legible under any terminal profile.
//
// It is two halves with two copy disciplines. The header — the measure, the glyph set, the
// prompt padding, the spinner stops and the raw colours — is small and held by value: the facts in
// it that move at runtime (measure, padPrompts, glyphs) are written on the Model's own copy. The
// styles are not: every lipgloss.Style lives in one [themeStyles], built only by [newTheme] and
// reached through the embedded pointer, so `th.toolLabel` reads compile as they did while a copy of
// the theme — and of the value-copied Model that holds it (ADR 0011) — copies one word instead of
// some fifty Styles. The pointer is shared by every copy, which is why the styles are IMMUTABLE
// once built: nothing writes a style field after newTheme returns, and a scheme switch replaces
// the whole theme rather than editing it (applyColorScheme). TestThemeStylesAreWrittenOnlyByNewTheme
// guards the first half of that, TestSchemeSwitchLeavesAnEarlierCopysStylesAlone the second.
type theme struct {
	// themeStyles is every style this theme paints with, shared by every copy of the theme and
	// never written after newTheme (the type comment above). A zero theme — a Model{} literal in
	// a test — holds nil here, so it must not reach a style.
	*themeStyles

	// spans is the tool rows' bare roles as span painters (toolSpans): styles of themeStyles, painting
	// a short span without lipgloss's block pipeline. It is a pointer of its own for themeStyles'
	// reason — some of those styles again — and under its discipline: built from those styles in
	// newTheme, shared by every copy and never written after. A zero theme holds nil here too.
	spans *toolSpans

	// measure is the TUI's display-width authority (width.go): the one answer to "how many
	// terminal columns does this occupy", following whatever measure the painter itself uses. It
	// rides on the theme because the theme is already handed to every free renderer function, so
	// the layout code reaches its measure exactly where it reaches its styles — and because a
	// widthAuthority is a plain value, the theme stays as copy-safe as it was (ADR 0011).
	measure widthAuthority

	// glyphs is the drawn marker glyphs this theme paints with (glyphSet). newTheme seats
	// defaultGlyphs; newModel and the `ui.glyphs` apply seat the configured set over it (glyphsFor),
	// and applyColorScheme carries it across a rebuild, as it does measure and padPrompts.
	glyphs glyphSet

	// padPrompts says whether a sent prompt block is painted with its half rows (promptPad). newTheme
	// sets it; a profile with no colour to paint the half in has nothing to draw them with, so the
	// terminal's colour-profile answer clears it (Update's tea.ColorProfileMsg case, padsPrompts) and
	// the blank separators come back. applyColorScheme carries it across a rebuild like measure.
	padPrompts bool

	// spinnerStops are the status-line colour loop's waypoints — the scheme's four `spinner-*`
	// roles, converted into the space the blend works in (buildSpinnerStops, spinner.go). They ride
	// on the theme rather than in a package var because a package var is built once at init and a
	// scheme switch happens at runtime: the loop has to follow the switch like every other colour.
	// The slice is built inside newTheme and never mutated afterwards, so the copies the value-copied
	// Model makes of the theme all share one backing array and none of them can disagree about it —
	// the same sharing discipline theme.measure carries (ADR 0030), and no no-copy type in sight
	// (ADR 0011).
	spinnerStops []colorful.Color

	// The raw colours, for the handful of places that paint with a COLOUR rather than with a whole
	// style: a widget the theme does not own (the textarea's four background slots, fillInput), a
	// field laid under someone else's style (popup.go's blackFill, the gauge's partial cell), and a
	// tone chosen per value rather than per role (the footer's mode marker, [theme.modeColor]).
	// Before ADR 0040 those sites read the package-level palette vars directly, which is exactly what
	// a runtime scheme switch cannot reach — so the theme carries them and the palette is gone. They
	// are plain lipgloss.Color values (a string type), so the theme stays copy-safe (ADR 0011).
	surface color.Color // the `surface` role: the input box's interior, the status field, a popup pane's fill
	chrome  color.Color // the `chrome` role: the user block's field, the borders, the gauge's track
	muted   color.Color // the `muted` role: the dim tone, and modeColor's off-ladder fallback
	errorFg color.Color // the `error` role: the footer's offline segment and its `git refused` marker (footerToneError), painted onto footerText

	// The four autonomy-mode marker colours, warming up the privilege ladder (least → most
	// autonomous): plan turquoise-green, ask-before green, allow-edits blue, auto orange.
	// [theme.modeColor] is the only reader.
	modePlan       color.Color
	modeAskBefore  color.Color
	modeAllowEdits color.Color
	modeAuto       color.Color
}

// themeStyles is the theme's lipgloss styles: the half of [theme] that is built once per scheme by
// [newTheme] and shared, read-only, by every copy of the theme that embeds it. A lipgloss.Style holds
// no self-referential no-copy type and its whole API returns new Styles, so reading one through a
// shared pointer is as safe as reading a copy; writing one is what the sharing forbids.
type themeStyles struct {
	userBlock     lipgloss.Style // white on dark-gray, full-width block (the last user prompt)
	promptPad     lipgloss.Style // the ▄/▀ half rows padding a sent prompt block (renderUserBlock): the block's `chrome` gray as the glyph's FOREGROUND on no background, so half of each cell is the block's field and the other half the terminal's own
	breadcrumb    lipgloss.Style // the run view's sticky header (breadcrumbRow): prompt-white on the `surface` field the input box and the status line already share, so the header reads as one of the frame's black bands rather than as a prompt block it is not
	promptToggle  lipgloss.Style // the see-more / see-less marker a long prompt block carries near its right edge (renderUserBlock): bold light gray-blue on the block's OWN dark-gray field, held a promptMarkerMargin off the edge, so the toggle reads as an affordance sitting inside the block rather than as another row of what the human wrote
	toolHeader    lipgloss.Style // the ✦ Label target header
	toolStar      lipgloss.Style // a tool block's leading ✦ (paintStar): the scheme's `tool-header` role, NOT bold — the star alone, so the header text beside it keeps its own painting (a call's label, or an umbrella's Group summary phrases, remainder and diffstat base, in toolLabel) and a borrowed glyph (a Firing's ⟳) or the live blink's bare cell keeps its own
	toolLabel     lipgloss.Style // the tool label inside that header (bold, in the scheme's `tool-header` role — a tone of the header's own, no longer borrowed from the `code` role inline code and fenced blocks carry)
	toolIndicator lipgloss.Style // the ▶/▼ state indicator at the right edge of a toggleable block's leader row (or trailing the label where the targetless shape puts it on the header): the detail tone, deliberately NOT toolLabel's gold, so the affordance reads as chrome beside the text rather than as part of it
	toolDetail    lipgloss.Style // the ┝/┕ branch detail lines of a COLLAPSED block (dim)
	// toolDetailBright is toolDetail's open twin: the same lines once the block they belong to is
	// expanded, a step out of the collapsed dim (the scheme's `muted-bright` role against
	// toolDetail's `muted`), so what a reader opened stands out from the collapsed blocks around it.
	// A block is opened to be read, and the dim a scrollback of closed blocks wants — where the eye
	// is skimming past the blocks rather than into one — is a step too quiet for the output someone
	// just asked to see. ONE step, deliberately: the two tones have to read as the same voice at two
	// volumes, so a block does not change what it IS by being opened. That is why the pair is two
	// roles of one ramp rather than two free colours, and why the shipped schemes are guarded to keep
	// them apart in each direction their terminal calls "brighter" (design call 9 of
	// docs/plans/archived/"2026-08-06 - 03"; TestBuiltinSchemesKeepBothMutedStepsDistinct).
	//
	// EVERY detail line rides this ramp, a diff line included: a diff line's text is the plain tone
	// of its state like any other, and what says added or removed is the BAND under it (diffAdded /
	// diffRemoved), which is constant across the two states. Colour-as-meaning and tone-as-emphasis
	// sit on two different surfaces, so neither has to borrow the other's channel (detailStyle). The
	// chrome a block wears (toolIndicator, the remainder marker, the open member's gutter) stays dim
	// in both, because the affordances are not what the reader opened the block for. The outcome slot
	// is not on this ramp at all: it takes the marker role, which has a step of its own for the open
	// state (toolMarkerBright, summaryStyle).
	toolDetailBright lipgloss.Style
	toolLeader       lipgloss.Style // the ╌ run carrying a tool row's eye from its target to the outcome slot at the row's edge (its own `tool-leader` role, seeded from `muted`): chrome like the ▶ it runs up to, so the dots never read as content — and its own role so a scheme can damp them without moving the indicator with them
	toolMarker       lipgloss.Style // the synthesized "+N more lines" remainder marker beneath a hidden body, and the outcome slot at a tool row's right edge (summaryStyle — with two verdicts overriding it: a failure's red, and the `success` green of a finished delegation's `done`): its own `tool-marker` role (a warm orange under `dark`, a cooler blue under `light`), no background and no bold weight, so a marker is never mistakable for a body line that happens to open with "+" — the prompt block's see-more keeps the heavier promptToggle treatment
	// toolMarkerBright is toolMarker's open step, the same one-ramp pair toolDetail /
	// toolDetailBright models one level down (the scheme's `tool-marker-bright` role): the outcome
	// slot of an EXPANDED block, a step out of the collapsed slots around it. It is the marker role
	// and not the detail gray that paints the slot because the slot is apogee's reading of what the
	// call came to — "12 lines", "exit 0 · 1.2s" — rather than a line of the output itself, so it
	// speaks in the same voice as the marker that counts the body away (design call 2 of
	// docs/plans/archived/"2026-08-11 - 00"). A stated role rather than a tone computed at render time, since
	// every colour on screen is a role a scheme can name (ADR 0040).
	toolMarkerBright lipgloss.Style
	subRail          lipgloss.Style // the sub-agent frame: the │ rail down a Depth > 0 block, the ┌ that opened a delegation's header row and the ┊ that closed its span (both pre-ADR 0063) (toolLabel's `tool-header` role — one tone for the whole frame)
	// successMark is what a FINISHED delegation is marked with (the scheme's `success` role, green):
	// the ✓ after its name, and the `done` verdict in its outcome slot (summaryStyle) — one style
	// for both, so the two marks on one run cannot come to disagree about the colour of finishing.
	// It is errorText's counterpart, and read as one — the two are what the transcript says about
	// how something came out. It is a foreground alone, with no bold weight, because the mark is a
	// small punctuation of a row the reader is skimming rather than a verdict shouted at them; the
	// red that DOES shout belongs to a failure, which wears no glyph of its own (design call 6).
	successMark lipgloss.Style
	skillAccent lipgloss.Style // an invoked "/id" token INSIDE a sent user block (violet on the block's own dark-gray field): skillToken's transcript twin, and the whole of what now says a message invoked a skill
	skillToken  lipgloss.Style // a RESOLVING inline "/id" token in the prompt box (violet on the box's black)
	fileToken   lipgloss.Style // a RESOLVING inline "@path" token in the prompt box (the scheme's `file-ref` role on the box's black — a pale green under `dark`, an olive one under `light`)
	selection   lipgloss.Style // the prompt's mouse drag-selection highlight (white on blue)
	// diffAdded and diffRemoved are the BACKGROUND BANDS an added / a removed diff body line sits
	// on (the scheme's `diff-add-bg` / `diff-del-bg` roles) — a background and nothing else, on
	// purpose: detailStyle composes the band under the plain detail tone of the block's state, so the
	// text of a diff line reads exactly like the text around it and the band alone carries which way
	// the line went. A foreground here would put the signal back on the glyphs and make the tone step
	// an open block takes fight with it. The `-`/`+` marker column is inside the banded run, a glyph
	// signal riding the band rather than a coloured mark of its own (ADR 0052's 2026-08-19 amendment);
	// the band's full-row width is the painters' business (wrap.go, splitdiff.go).
	diffAdded    lipgloss.Style
	diffRemoved  lipgloss.Style
	errorText    lipgloss.Style // a recovered-fault notice
	noteText     lipgloss.Style // a neutral note (cancelled, approval record) + a presentation's status line
	queuedText   lipgloss.Style // a staged-interjection strip row: faint on black, painted edge to edge so the strip reads as one band (its own role, deliberately not statusBar's)
	presentTitle lipgloss.Style // the ▤ marker and title of a presented document (bold white — a deliverable reads as a heading, not as plumbing; its path and URL stay unstyled so the terminal linkifies plain text)

	// Markdown styles for assistant chat text (markdown.go): **bold** weight, <u>underline</u>,
	// ## headings as bold white, `inline code` and ``` fenced blocks ``` in the scheme's `code` role,
	// and the dim frame a table draws around its columns.
	mdBold        lipgloss.Style // **bold** span
	mdUnderline   lipgloss.Style // <u>underline</u> span — SGR 4 and nothing else, so the underlined run keeps whatever colour it stands in
	mdHeading     lipgloss.Style // # … ###### heading line (bold white)
	mdCode        lipgloss.Style // `inline code` span (the `code` role)
	mdCodeBlock   lipgloss.Style // a ``` fenced ``` code-block line (the `code` role)
	mdRule        lipgloss.Style // a markdown table's whole frame: the ─ run under its header, the ─ runs between its body rows, and the │ divider between its columns (with the ┼ where the two meet) — faint, because the frame frames the columns and is not content
	inputBorder   lipgloss.Style // the rounded, dark-gray, black-bg input box — a closed frame, bottom edge included
	startupBorder lipgloss.Style // the one-time start-up card: the prompt box's rounded glyphs, no black fill (transparent, self-closing) — shares its shape with popupBorder
	popupBorder   lipgloss.Style // selector-popup chrome (renderPopup): startupBorder's rounded shape, filled solid black so the pane reads as a distinct overlay
	popupBody     lipgloss.Style // a popup's wrapped body block (renderPopup): normal white on black — between presentTitle (bold) and statusFaint (chrome) in the hierarchy
	popupBodyLead lipgloss.Style // the LABEL a popup's body block may open with (popupSpec.bodyLead — the /settings header's "Description:"): popupBody bolded, so the label reads as the heading of the sentence it leads rather than as a second colour inside it
	popupHeading  lipgloss.Style // a SECTION header row inside a popup's row list (popupRowHeading — /settings' UPSTREAM, AUTONOMY, …): white on the pane's black, one weight above the faint rows it opens, so the divisions of a long list are found without being read (docs/layout/settings-screen-layout.md)
	popupEdit     lipgloss.Style // the row a pane is EDITING (popupRowEditing): the selection's own full-width bar with its text lit in the accent tone instead of white — the row is selected either way, and what the colour says is that the next keypress goes INTO it
	popupAccent   lipgloss.Style // the SELECTED row of a MENU-style popup (popupSpec.menuRows): its ❯ and its label lit as one bold run of the `code` role on the pane's black, with no highlight bar behind them — the cue th.userBlock's full-width bar is replaced by wherever a pane is a menu rather than a list
	statusFaint   lipgloss.Style // dim status text, bg-free (approval/ask prompts)
	statusBar     lipgloss.Style // status-line segments: faint on black
	spinnerBase   lipgloss.Style // the spinner's field (status line and pop-up loading row): the surface black, with no foreground of its own so an uncoloured glyph keeps the terminal's text colour — the colour loop layers a per-frame foreground onto it (spinner.go)
	statusError   lipgloss.Style // status-line "error" token: red bold on black
	statusWarning lipgloss.Style // status-line qualifier (the `warning` role on the bar's black): amber, and deliberately NOT bold — it tints a fact onto a running phrase rather than announcing a fault the way statusError does
	chromeRule    lipgloss.Style // the prompt box's own border hairline (dark gray on black): the rule runes and corners inputElisionEdge composes the box's top border row from
	hairline      lipgloss.Style // both chrome hairlines — the ▔ above the status line and the ▁ under the footer — a dimmer rule (the `divider` role) so they recede
	footerText    lipgloss.Style // the footer's content (faint on black)
	footerWarning lipgloss.Style // a footer git count in the warning tone (footerToneWarning): the `warning` role on the footer's black
	footerSuccess lipgloss.Style // a footer git count in the success tone (footerToneSuccess), and the Auto mode marker's " · confined" word: the `success` role on the footer's black
	footerAccent  lipgloss.Style // the footer's model name (Model.footerToned) unless `ui.footer.colors` names it: the `footer-accent` role on the footer's black
	scrollThumb   lipgloss.Style // the transcript scroll-bar thumb (the position marker)
	scrollTrack   lipgloss.Style // the transcript scroll-bar track (the dim groove behind it)
	panelCurrent  lipgloss.Style // the side panel's current task (its ▸ and text) in the `code` role, the one row of the task list the eye is sent to
	panelWaiting  lipgloss.Style // a waiting sub-agent row's glyph (glyphSet.waiting): the `warning` role on the panel's own field — no background, which statusWarning and footerWarning carry for their bars
	panelDragRule lipgloss.Style // the side panel's separator while a drag resizes it: bold in the `code` role, the accent tone, against the scroll track's `chrome` rule it is otherwise (sidepanel.go)

	// Context-fill gauge (statusLine). The bar is a solid two-tone strip in the
	// llama-launcher style: gaugeFill paints the filled portion (full blocks + an eighth-block
	// partial cell), gaugeTrack the dark-gray groove behind the empty remainder.
	gaugeFill lipgloss.Style // the gauge's filled portion (periwinkle)
	// gaugeSystem and gaugeTools are the ink of the side panel's other two shares: foreground only,
	// because the panel stands on the terminal's own background.
	gaugeSystem lipgloss.Style // the panel bar's system share
	gaugeTools  lipgloss.Style // the panel bar's tools share
	gaugeTrack  lipgloss.Style // the gauge's empty track (dark-gray background)
}

// The two texts a spanPainter renders through lipgloss when it is built. spanProbe is the one its
// role's SGR open and close are read off — any text works that cannot occur inside an SGR sequence.
// spanCheck is a second span of another width, with a space in it, painted to prove the open and
// close fit it too: a style that pads, aligns, frames or styles spaces apart paints it some other
// way, and is then not bare.
const (
	spanProbe = "x"
	spanCheck = "x y"
)

// spanPainter paints one BARE role — a foreground, a weight, nothing that lays out — onto a span of
// text byte-identically to that role's lipgloss.Style.Render, without paying for the style's block
// pipeline (border, padding, margin and alignment passes, each of which a bare role skips only after
// asking) on every call. A cold repaint paints thousands of such spans, one per segment of every
// tool row, and that pipeline was the bulk of what it cost.
//
// The SGR it wraps a span in is derived once, from lipgloss itself, by rendering spanProbe: whatever
// lipgloss writes around the probe is what it writes around any single line of text a bare role is
// handed. The fast path holds only for that input — one line, no tab — because lipgloss rewrites
// the rest (a tab expands to its tab width, each line of a multi-line text is wrapped on its own),
// so a span carrying a tab or a newline is handed to the style's own Render instead. A style that is
// not bare — one whose open and close do not also paint spanCheck exactly — always falls back.
// TestSpanPainterMatchesLipgloss proves the identity for every role toolSpans holds.
type spanPainter struct {
	style lipgloss.Style
	open  string
	close string
	bare  bool
}

// newSpanPainter derives style's span painter. It renders style twice, so it belongs where the
// styles are built (newTheme) and never in a paint path.
func newSpanPainter(style lipgloss.Style) spanPainter {
	open, close, found := strings.Cut(style.Render(spanProbe), spanProbe)
	bare := found && style.Render(spanCheck) == open+spanCheck+close
	return spanPainter{style: style, open: open, close: close, bare: bare}
}

// Render paints text in the painter's role: byte-identical to the role's lipgloss.Style.Render of
// the same text, cheaply on a single tab-free line and through that Render otherwise.
func (p spanPainter) Render(text string) string {
	if !p.bare || strings.ContainsAny(text, "\t\n") {
		return p.style.Render(text)
	}
	return p.open + text + p.close
}

// toolSpans is the bare roles a tool row paints its segments in — the leader row (leaderRowIn), its
// right-edge indicator (indicatorRow) and the headers above them (renderToolBlock, umbrellaHeader,
// renderSuperGroup's type rows) — each as a spanPainter over the [themeStyles] role it names. The
// detail tones and the rail's gold are here for the leader row's target and marker (detailSpan,
// paintRowMarker); a detail line that bands a whole row keeps its lipgloss.Style (detailStyle).
type toolSpans struct {
	toolStar         spanPainter
	toolLabel        spanPainter
	toolHeader       spanPainter
	toolIndicator    spanPainter
	toolLeader       spanPainter
	toolMarker       spanPainter
	toolMarkerBright spanPainter
	toolDetail       spanPainter
	toolDetailBright spanPainter
	subRail          spanPainter
	errorText        spanPainter
	successMark      spanPainter
}

// newToolSpans derives the tool rows' span painters from the styles they paint.
func newToolSpans(styles *themeStyles) *toolSpans {
	return &toolSpans{
		toolStar:         newSpanPainter(styles.toolStar),
		toolLabel:        newSpanPainter(styles.toolLabel),
		toolHeader:       newSpanPainter(styles.toolHeader),
		toolIndicator:    newSpanPainter(styles.toolIndicator),
		toolLeader:       newSpanPainter(styles.toolLeader),
		toolMarker:       newSpanPainter(styles.toolMarker),
		toolMarkerBright: newSpanPainter(styles.toolMarkerBright),
		toolDetail:       newSpanPainter(styles.toolDetail),
		toolDetailBright: newSpanPainter(styles.toolDetailBright),
		subRail:          newSpanPainter(styles.subRail),
		errorText:        newSpanPainter(styles.errorText),
		successMark:      newSpanPainter(styles.successMark),
	}
}

// modeColor maps an autonomy mode to its footer-marker colour. An unknown mode falls back to the
// muted tone, so an off-ladder value is never invisible.
func (th theme) modeColor(m domain.Mode) color.Color {
	switch m {
	case domain.ModePlan:
		return th.modePlan
	case domain.ModeAskBefore:
		return th.modeAskBefore
	case domain.ModeAllowEdits:
		return th.modeAllowEdits
	case domain.ModeAuto:
		return th.modeAuto
	default:
		return th.muted
	}
}

// footerToneStyle is the style a piece of the footer's git segment paints in: the tone's role on
// the footer's own field, and the footer's own muted text for the muted tone or an unknown one. The
// error tone is painted the way the offline segment is ([Model.footerLeft]).
func (th theme) footerToneStyle(tone footerTone) lipgloss.Style {
	switch tone {
	case footerToneWarning:
		return th.footerWarning
	case footerToneSuccess:
		return th.footerSuccess
	case footerToneError:
		return th.footerText.Foreground(th.errorFg)
	default:
		return th.footerText
	}
}

// newTheme builds the styles from a colour scheme — the 32 semantic roles of ADR 0040, resolved
// before it is called (the renderer never reads a scheme file itself). It is the ONE seam between a
// scheme and the look: calling it again with another scheme rebuilds every style, which is what a
// live scheme switch does (settingsApplyLocal).
//
// The input border is a CLOSED rounded frame: the box owns its own ╰─╯ bottom edge, and the footer
// below it is a frameless line rather than the shared bottom half of the box's chrome (layout.md).
// That is why nothing here has to compose junction corners by hand any more — one lipgloss.Border
// draws the whole box.
func newTheme(s scheme.Scheme) theme {
	// The scheme's roles, bound once and read by everything below. A role is named here by what it
	// MEANS, not by the tone the dark scheme happens to give it, so the styles keep reading as
	// arguments about hierarchy under a scheme that inverts every value.
	var (
		userText       = lipgloss.Color(s.UserText)
		chrome         = lipgloss.Color(s.Chrome)
		divider        = lipgloss.Color(s.Divider)
		surface        = lipgloss.Color(s.Surface)
		muted          = lipgloss.Color(s.Muted)
		openDetail     = lipgloss.Color(s.MutedBright)
		diffAddBg      = lipgloss.Color(s.DiffAddBg)
		diffDelBg      = lipgloss.Color(s.DiffDelBg)
		errFg          = lipgloss.Color(s.Error)
		successFg      = lipgloss.Color(s.Success)
		warningFg      = lipgloss.Color(s.Warning)
		code           = lipgloss.Color(s.Code)
		toolHeaderFg   = lipgloss.Color(s.ToolHeader)
		modePlan       = lipgloss.Color(s.ModePlan)
		modeAskBefore  = lipgloss.Color(s.ModeAskBefore)
		modeAllowEdits = lipgloss.Color(s.ModeAllowEdits)
		modeAuto       = lipgloss.Color(s.ModeAuto)
		skill          = lipgloss.Color(s.Skill)
		fileRef        = lipgloss.Color(s.FileRef)
		promptToggleFg = lipgloss.Color(s.PromptToggle)
		toolMarkerFg   = lipgloss.Color(s.ToolMarker)
		openMarker     = lipgloss.Color(s.ToolMarkerBright)
		toolLeaderFg   = lipgloss.Color(s.ToolLeader)
		footerAccentFg = lipgloss.Color(s.FooterAccent)
		gauge          = lipgloss.Color(s.Gauge)
		gaugeSystemFg  = lipgloss.Color(s.GaugeSystem)
		gaugeToolsFg   = lipgloss.Color(s.GaugeTools)
		selectionFill  = lipgloss.Color(s.Selection)
	)

	th := theme{
		// The painter's own starting measure. It moves only when the terminal tells the program
		// the painter moved (Update's tea.ModeReportMsg case) — which makes every rebuild of a
		// theme on a LIVE screen the second mover, in the opposite direction: applyColorScheme
		// (settingsapply.go) rebuilds the theme for a new palette while the painter stayed where
		// it was, so it reads the measure off the outgoing theme and re-arms it on this one.
		// Any future live rebuild owes the same carry-over.
		measure:    newWidthAuthority(),
		glyphs:     defaultGlyphs,
		padPrompts: true,

		// The colour loop's waypoints, in the order it visits them: violet → green → amber → pink
		// and back to violet under the dark scheme. Converting them here is what makes the loop a
		// property of the ACTIVE scheme instead of of the binary.
		spinnerStops: buildSpinnerStops(
			lipgloss.Color(s.Spinner1),
			lipgloss.Color(s.Spinner2),
			lipgloss.Color(s.Spinner3),
			lipgloss.Color(s.Spinner4),
		),

		// The raw colours the call sites that paint without a style reach for.
		surface:        surface,
		chrome:         chrome,
		muted:          muted,
		errorFg:        errFg,
		modePlan:       modePlan,
		modeAskBefore:  modeAskBefore,
		modeAllowEdits: modeAllowEdits,
		modeAuto:       modeAuto,

		// The styles, built here and nowhere else: every copy of this theme shares them, so none is
		// written after this literal (the theme type comment; TestThemeStylesAreWrittenOnlyByNewTheme).
		themeStyles: &themeStyles{
			userBlock: lipgloss.NewStyle().Foreground(userText).Background(chrome),
			promptPad: lipgloss.NewStyle().Foreground(chrome),
			// The run view's header is NOT a prompt block, so it stops borrowing the prompt block's
			// gray: it is the same black field the input box and the status line stand on, which is
			// what makes the view read as one frame with a band top and bottom (layout.md, "The
			// breadcrumb is the header").
			breadcrumb: lipgloss.NewStyle().Foreground(userText).Background(surface),
			// The collapse marker keeps the block's background and changes everything else: a light
			// gray-blue, bolded, against the dark-gray field the prompt text is white on. It is the one
			// run inside the block that is apogee talking rather than the human, and the hue says so by
			// cooling away from the prompt's white rather than by competing with it — a marker that
			// shouts is one you stop reading past.
			promptToggle:     lipgloss.NewStyle().Bold(true).Foreground(promptToggleFg).Background(chrome),
			toolHeader:       lipgloss.NewStyle(),
			toolStar:         lipgloss.NewStyle().Foreground(toolHeaderFg),
			toolLabel:        lipgloss.NewStyle().Bold(true).Foreground(toolHeaderFg),
			toolIndicator:    lipgloss.NewStyle().Foreground(muted),
			toolDetail:       lipgloss.NewStyle().Foreground(muted),
			toolDetailBright: lipgloss.NewStyle().Foreground(openDetail),
			toolLeader:       lipgloss.NewStyle().Foreground(toolLeaderFg),
			toolMarker:       lipgloss.NewStyle().Foreground(toolMarkerFg),
			toolMarkerBright: lipgloss.NewStyle().Foreground(openMarker),
			subRail:          lipgloss.NewStyle().Foreground(toolHeaderFg),
			successMark:      lipgloss.NewStyle().Foreground(successFg),
			// The inline token accents are one act on two fields: the skill's violet moves to the
			// FOREGROUND and the background stays whatever the token is standing on — the prompt box's
			// black while the message is being typed, the user block's dark gray once it is sent — so an
			// accented token reads as one word of the sentence it stands in rather than as a badge pasted
			// over the field. Carrying the field is not cosmetic: a style with the wrong background cuts a
			// notch of the other colour through the block wherever a token lands.
			skillAccent:  lipgloss.NewStyle().Foreground(skill).Background(chrome),
			skillToken:   lipgloss.NewStyle().Foreground(skill).Background(surface),
			fileToken:    lipgloss.NewStyle().Foreground(fileRef).Background(surface),
			selection:    lipgloss.NewStyle().Foreground(userText).Background(selectionFill),
			diffAdded:    lipgloss.NewStyle().Background(diffAddBg),
			diffRemoved:  lipgloss.NewStyle().Background(diffDelBg),
			errorText:    lipgloss.NewStyle().Foreground(errFg).Bold(true),
			noteText:     lipgloss.NewStyle().Foreground(muted),
			queuedText:   lipgloss.NewStyle().Foreground(muted).Background(surface),
			presentTitle: lipgloss.NewStyle().Bold(true).Foreground(userText),
			mdBold:       lipgloss.NewStyle().Bold(true),
			mdUnderline:  lipgloss.NewStyle().Underline(true),
			mdHeading:    lipgloss.NewStyle().Bold(true).Foreground(userText),
			mdCode:       lipgloss.NewStyle().Foreground(code),
			mdCodeBlock:  lipgloss.NewStyle().Foreground(code),
			mdRule:       lipgloss.NewStyle().Foreground(muted),
			inputBorder: lipgloss.NewStyle().
				Border(lipgloss.RoundedBorder()). // all four edges: ╭ ╮ ╰ ╯ — the box closes its own frame
				BorderForeground(chrome).
				BorderBackground(surface).
				Background(surface).
				Padding(0, 1),
			startupBorder: lipgloss.NewStyle().
				Border(lipgloss.RoundedBorder()). // same glyphs as the prompt box: ╭ ╮ ╰ ╯ ─ │
				BorderForeground(chrome).         // same border tone
				Padding(0, 1),                    // no Background / no BorderBackground → transparent, self-closing card
			popupBorder: lipgloss.NewStyle(). // selector-popup chrome — startupBorder's shape, but filled solid black (renderPopup)
								Border(lipgloss.RoundedBorder()).
								BorderForeground(chrome).
								BorderBackground(surface).
								Background(surface).
								Padding(0, 1),
			popupBody: lipgloss.NewStyle().Foreground(userText).Background(surface), // wrapped body prose: normal white, not bold (title) nor faint (chrome)
			// The body's label and the row list's section headers are the same argument in two places:
			// white where the prose around them is white and the chrome below them is faint, so a heading
			// is told from what it heads by WEIGHT and by tone rather than by a rule or a badge. The label
			// is bolded because it stands inside a line it shares with the text it introduces; a section
			// header has a line of its own and needs no more than the tone to be found.
			popupBodyLead: lipgloss.NewStyle().Bold(true).Foreground(userText).Background(surface),
			popupHeading:  lipgloss.NewStyle().Foreground(userText).Background(surface),
			// An edited row keeps the selection's dark-gray field — it IS the selected row — and changes
			// what is written on it: the accent tone the theme spends on "this is apogee's own", bolded
			// against the white the same bar carries when the row is merely highlighted. Light rather than
			// a second block of colour, popupAccent's argument on a field that is already there.
			popupEdit: lipgloss.NewStyle().Bold(true).Foreground(code).Background(chrome),
			// A menu's selected row is marked by LIGHT rather than by a block of colour: bold in the
			// accent tone the theme already spends on "this is apogee's own" — the `code` role, the tone
			// inline code and fenced code blocks carry (the tool label and the sub-agent rail have their own
			// `tool-header` role now, and the auto-mode marker its `mode-auto` one) — against the faint gray
			// the other rows keep. The contrast between the two IS the cue, which is why the row needs no
			// bar behind it: a full-width highlight on a four-row decision menu paints a quarter of the
			// pane a second colour and reads as a banner, not as a pointer. The black is the pane's own
			// field, carried the way skillAccent carries the field it stands on, so the lit run sits IN
			// the pane instead of cutting a notch of another background through it.
			popupAccent: lipgloss.NewStyle().Bold(true).Foreground(code).Background(surface),
			statusFaint: lipgloss.NewStyle().Foreground(muted),
			statusBar:   lipgloss.NewStyle().Foreground(muted).Background(surface),
			spinnerBase: lipgloss.NewStyle().Background(surface), // match the status bar's black field
			statusError: lipgloss.NewStyle().Foreground(errFg).Bold(true).Background(surface),
			// The bar's second voice, one rung below the error token: the `warning` role on the same
			// black field, and no bold. Weight is what statusError spends to make a fault unmissable;
			// a qualifier hung off a phrase that is still running has to be readable as a tint on that
			// phrase, so it takes the colour and leaves the weight alone.
			statusWarning: lipgloss.NewStyle().Foreground(warningFg).Background(surface),
			chromeRule:    lipgloss.NewStyle().Foreground(chrome).Background(surface),
			hairline:      lipgloss.NewStyle().Foreground(divider).Background(surface),
			footerText:    lipgloss.NewStyle().Foreground(muted).Background(surface),
			// A git count's tone is its meaning (footerTone): the footer's own field, with the
			// role's colour and no weight, so a count reads as a fact in the row rather than an alarm.
			// The model is the footer's one accent among its facts, a tint rather than a meaning: its
			// own `footer-accent` role on the same field, and no weight either.
			footerWarning: lipgloss.NewStyle().Foreground(warningFg).Background(surface),
			footerSuccess: lipgloss.NewStyle().Foreground(successFg).Background(surface),
			footerAccent:  lipgloss.NewStyle().Foreground(footerAccentFg).Background(surface),
			scrollThumb:   lipgloss.NewStyle().Foreground(muted),
			scrollTrack:   lipgloss.NewStyle().Foreground(chrome),
			panelCurrent:  lipgloss.NewStyle().Foreground(code),
			panelWaiting:  lipgloss.NewStyle().Foreground(warningFg),
			panelDragRule: lipgloss.NewStyle().Bold(true).Foreground(code),
			gaugeFill:     lipgloss.NewStyle().Foreground(gauge).Background(surface),
			gaugeSystem:   lipgloss.NewStyle().Foreground(gaugeSystemFg),
			gaugeTools:    lipgloss.NewStyle().Foreground(gaugeToolsFg),
			gaugeTrack:    lipgloss.NewStyle().Background(chrome),
		},
	}
	th.spans = newToolSpans(th.themeStyles)
	return th
}

// padsPrompts says whether a terminal of this colour profile paints a sent prompt block's half rows.
// A half row is a ▄ or ▀ drawn in the block's gray, so a profile that carries no colour
// (colorprofile.Ascii, colorprofile.NoTTY) would draw a row of bare glyphs instead; every other
// profile paints them. The two are named rather than compared by order: `> Ascii` would also reject
// colorprofile.Unknown, the zero value, which says nothing about the terminal's colour.
func padsPrompts(p colorprofile.Profile) bool {
	return p != colorprofile.Ascii && p != colorprofile.NoTTY
}
