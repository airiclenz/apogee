package tui

import (
	"image/color"
	"math"
	"math/bits"
	"time"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
	"github.com/airiclenz/apogee/internal/domain"
	colorful "github.com/lucasb-eyer/go-colorful"
)

// ----------------------------------------------------------------------------
// The status-line spinner (the running state's animation)
// ----------------------------------------------------------------------------
//
// The spinner is this package's own animation rather than a charm.land/bubbles/v2/spinner
// widget. The widget renders frames[i] through one fixed lipgloss.Style, which leaves no room
// for a glyph CHOSEN per frame or a colour COMPUTED per frame — both of which the spinner
// styles need. Here the frame index is the input to a pure function instead of an index into a
// literal, so a style can derive its glyph and a colour can be blended per frame.
//
// Every frame is a pure function of [spinnerAnim.frame]. That is not a stylistic preference: the
// Model is a value type copied on every Update (ADR 0011; doc.go), so animation state may hold
// no RNG handle and no self-referential no-copy type — a *rand.Rand would be shared across
// copies and advance from the ones Update discards. Plain ints in, glyph out: identical no
// matter how often View runs, and testable without a clock.
//
// What the widget gave for free and this file must replace: its TickMsg carried an id and a tag,
// so re-arming while a tick was still in flight could not leave two chains running. The animation
// reproduces that as a generation counter of its own ([spinnerAnim.gen]) — every [spinnerAnim.arm]
// opens a new generation and schedules the first tick of it, and the Update loop drops a tick from
// any older one, which is what keeps the frame rate from doubling after an approval prompt or an
// ask_user question re-arms the chain. WHEN the chain runs is the Model's one predicate
// ([Model.spinning]): a tick that lands while it does not hold is dropped and the chain dies.

// SpinnerStyle names a status-line animation. The vocabulary itself — the names, the default and
// the parse — lives in [domain] (uivocab.go), so internal/config can validate a `ui.spinner:`
// value without importing the renderer. This alias and the constants beside it keep every call
// site in this package spelling the type its own short way.
type SpinnerStyle = domain.SpinnerStyle

const (
	SpinnerSnake   = domain.SpinnerSnake
	SpinnerGlitter = domain.SpinnerGlitter
	SpinnerClassic = domain.SpinnerClassic
)

// ParseSpinnerStyle maps a config value onto a style: "" ⇒ the default, an unknown value an error
// naming the styles this build knows (the caller names the key it read the value from). It is
// [domain.ParseSpinnerStyle] under this package's name, kept because the binary's config layer and
// this package's own settings pane both call the door by that spelling.
func ParseSpinnerStyle(s string) (SpinnerStyle, error) { return domain.ParseSpinnerStyle(s) }

// classicFrames are the eight braille cells of the original status-line spinner — a single cell
// that appears to rotate. They are pinned, in this order, by
// TestSpinnerClassicMatchesLegacyFrames: classic is a permanently supported style, not a
// transitional fallback, so its look is a promise rather than an implementation detail.
var classicFrames = []string{"⣾", "⣽", "⣻", "⢿", "⡿", "⣟", "⣯", "⣷"}

// classicInterval holds each classic frame for a tenth of a second — the 10 fps the bundled
// bubbles spinners run at, and the rate this style has always run at.
const classicInterval = time.Second / 10

// classicGlyph paints classic's frame n: the eight-cell rotation, cycling. frame is never
// negative (arm zeroes it and a tick only increments it), so the modulo needs no guard.
func classicGlyph(frame int) string {
	return classicFrames[frame%len(classicFrames)]
}

// brailleBase is the braille block's origin: a cell is U+2800 plus the mask of the dots it lights,
// so U+2800 on its own is the blank cell — a PAINTED cell with no dots, not a space, which is what
// keeps a partly-empty frame from being trimmed as padding.
const brailleBase = 0x2800

// brailleDotBits maps a dot's place inside one braille cell — the cell's own column, then the row —
// onto its bit in that cell's mask. The block numbers its dots down the left column and then down
// the right (1,2,3 then 4,5,6) with the two low-vision dots 7 and 8 appended afterwards, which is
// why the fourth row jumps to 0x40/0x80 instead of continuing the run.
var brailleDotBits = [2][4]rune{
	{0x01, 0x02, 0x04, 0x40}, // the cell's left column:  dots 1, 2, 3, 7
	{0x08, 0x10, 0x20, 0x80}, // the cell's right column: dots 4, 5, 6, 8
}

// brailleDots is how many dots one cell of the block can light: eight, in its 8-dot form. It is both
// the width of a cell's mask in bits and the top of the density scale the glitter style breathes
// along, which is why the block spans 2^brailleDots cells.
const brailleDots = 8

// snakeRing walks the outer ring of the 4-column × 4-row dot grid that two braille cells form side
// by side, clockwise from the top-left, as (col, row) with cols 0–1 in the left cell and cols 2–3
// in the right. The frames are DERIVED from this table rather than hand-written — the table is the
// documentation of the shape — and TestSnakeFrames pins the twelve glyphs it derives, so the
// literals are the guard and this is the explanation.
var snakeRing = [12]struct{ col, row int }{
	{0, 0}, {1, 0}, {2, 0}, {3, 0}, // across the top, left to right
	{3, 1}, {3, 2}, {3, 3}, // down the right edge
	{2, 3}, {1, 3}, {0, 3}, // back across the bottom, right to left
	{0, 2}, {0, 1}, // up the left edge, closing the lap
}

// snakeLength is how much of the ring is lit at once: six of its twelve positions, so the snake is
// exactly half the ring and reads as one continuous arc with a visible gap behind its tail.
const snakeLength = 6

// snakeInterval gives the ring one lap a second — twelve positions, one position per frame.
const snakeInterval = time.Second / time.Duration(len(snakeRing))

// snakeGlyph paints snake's frame n: the six-position run of the ring starting at position n,
// wrapping, folded back into the two braille cells that carry it. frame is never negative (arm
// zeroes it and a tick only increments it), so the modulo needs no guard.
func snakeGlyph(frame int) string {
	cells := [2]rune{brailleBase, brailleBase}
	for i := 0; i < snakeLength; i++ {
		dot := snakeRing[(frame+i)%len(snakeRing)]
		cells[dot.col/2] |= brailleDotBits[dot.col%2][dot.row]
	}
	return string(cells[:])
}

// glitterBreath is one full swell-and-fall of the glitter style's density. It is deliberately slow
// against the rate the glyph itself re-rolls at: a slow breath with a slow glyph is a pulse, and the
// CONTRAST between the two — a six-second swell under a cell that changes every frame — is what
// makes this style read as glitter.
const glitterBreath = 6 * time.Second

// glitterInterval re-rolls the glyph twenty times a second: the fast half of that contrast, up from
// classic's ten. View composes pre-rendered viewport rows, so the extra repaints cost little — but
// the rate lives here as one named constant so backing it off is a one-line edit.
const glitterInterval = time.Second / 20

// glitterFramesPerBreath is how many frames one breath spans at this style's rate — 120, so the
// density creeps through the whole swell while the pair of cells is re-rolled 120 times.
const glitterFramesPerBreath = int(glitterBreath / glitterInterval)

// glitterCells is how many braille cells a glitter frame paints: two, side by side, each rolled
// independently. It is also the style's width in terminal columns, one per cell.
const glitterCells = 2

// brailleByDots buckets the braille block, U+2800 through U+28FF, by how many of a cell's dots are
// lit — the density sort. brailleByDots[n] holds every cell of density n, so the animation asks for a
// density and never needs to know a glyph. The bucket sizes are the binomials 1, 8, 28, 56, 70, 56,
// 28, 8, 1; the last holds only ⣿, which is why the breath tops out on a solid pair of cells.
var brailleByDots = buildBrailleByDots()

// buildBrailleByDots sorts the block by density, once, at package init. A cell is brailleBase plus
// the mask of the dots it lights, so a population count over the mask IS the cell's density.
func buildBrailleByDots() [brailleDots + 1][]rune {
	var buckets [brailleDots + 1][]rune
	for mask := 0; mask < 1<<brailleDots; mask++ {
		density := bits.OnesCount8(uint8(mask))
		buckets[density] = append(buckets[density], rune(brailleBase+mask))
	}
	return buckets
}

// glitterDensityScale maps the sine's 0..2 swing onto the block's density range: half the eight-dot
// span, so 1 + round(scale × (1 + sin)) is 1 at the trough and brailleDots at the peak.
const glitterDensityScale = float64(brailleDots-1) / 2

// glitterDensity is the breath: a sine over one framesPerBreath period, mapped onto 1..brailleDots
// dots. It never reaches 0 — a blank cell mid-run reads as a stalled spinner, not as a dim one. The
// period is a parameter rather than the constant so a test can breathe in its own number of frames.
func glitterDensity(frame, framesPerBreath int) int {
	phase := 2 * math.Pi * float64(frame%framesPerBreath) / float64(framesPerBreath)
	return 1 + int(math.Round(glitterDensityScale*(1+math.Sin(phase))))
}

// glitterFrameStride and glitterCellStride spread the (frame, cell) pair across the 64-bit space
// before the finaliser mixes it — the golden-ratio odd constant for the frame, a second odd constant
// for the cell — so consecutive frames, and the two cells of one frame, do not pick neighbouring
// members of the same bucket.
const (
	glitterFrameStride = 0x9E3779B97F4A7C15
	glitterCellStride  = 0xBF58476D1CE4E5B9
)

// glitterCell picks this frame's glyph for one cell out of the bucket the breath currently calls for.
// The pick is a HASH of (frame, cell), not a draw from a *rand.Rand: the Model is value-copied on
// every Update (ADR 0011), so an RNG handle would be shared across the copies and advance from the
// ones Update discards — the same frame would then paint differently depending on how often View
// ran. A hash keeps every frame a pure function of frame: reproducible in a test, stable under the
// copy. dots must be a density the block has cells for, 0..brailleDots, which is all glitterDensity
// ever yields; frame is never negative (arm zeroes it and a tick only increments it).
func glitterCell(frame, cell, dots int) rune {
	bucket := brailleByDots[dots]
	pick := splitmix64(uint64(frame)*glitterFrameStride + uint64(cell)*glitterCellStride)
	return bucket[pick%uint64(len(bucket))]
}

// splitmix64 is SplitMix64's finaliser — the avalanche step that turns a strided counter into a
// well-spread 64-bit value. Only the mixing function, not the generator: it holds no state, so it
// stays a pure function of its input, which is what the value-copied Model needs. The shift and
// multiply constants are the published ones and mean nothing on their own.
func splitmix64(x uint64) uint64 {
	x ^= x >> 30
	x *= 0xBF58476D1CE4E5B9
	x ^= x >> 27
	x *= 0x94D049BB133111EB
	x ^= x >> 31
	return x
}

// glitterGlyph paints glitter's frame n: both cells at the density the breath is on, each rolled
// independently, so the pair sparkles while the density swells and falls underneath it.
func glitterGlyph(frame int) string {
	dots := glitterDensity(frame, glitterFramesPerBreath)
	var cells [glitterCells]rune
	for cell := range cells {
		cells[cell] = glitterCell(frame, cell, dots)
	}
	return string(cells[:])
}

// spinnerSpec is one style's animation, as data: how long a single frame is held, how many
// terminal columns its glyph occupies, and the pure function that paints frame n.
type spinnerSpec struct {
	interval time.Duration
	width    int
	glyph    func(frame int) string
}

// spinnerSpecs is the registry of implemented styles — the set the renderer resolves against and
// the set TestSpinnerFrameWidth sweeps. A style declared above but absent here is a name this
// build parses without yet having an animation for it; [spinnerAnim.spec] resolves it to classic.
var spinnerSpecs = map[SpinnerStyle]spinnerSpec{
	SpinnerSnake:   {interval: snakeInterval, width: 2, glyph: snakeGlyph},
	SpinnerGlitter: {interval: glitterInterval, width: glitterCells, glyph: glitterGlyph},
	SpinnerClassic: {interval: classicInterval, width: 1, glyph: classicGlyph},
}

// The colour loop is ORTHOGONAL to the glyph animation: it is a flag beside the style in the UI
// preferences ([domain.UIPrefs].SpinnerColor), never a property of a style, so all three styles × colour on/off are valid combinations and every one of
// them renders. [spinnerAnim.view] is the single place the two compose — nothing below branches on
// the style to decide a colour, and no style carries one of its own.

// spinnerColorPeriod is one full lap of the colour loop in wall-clock time. It is the same ten
// seconds under every style: the period is the constant and the frame count is derived from the
// style's own interval (framesPerColorLoop), so a faster style takes more, smaller colour steps
// rather than a shorter lap.
const spinnerColorPeriod = 10 * time.Second

// The loop's waypoints are the scheme's four `spinner-*` roles, visited in order — violet → green →
// amber → pink and back to violet under the dark scheme. They live on the theme ([theme.spinnerStops],
// built in newTheme) rather than in a package var of this file, because a package var is fixed at init
// and the active scheme is not: a runtime scheme switch has to move the loop with it (ADR 0040). Named
// stops rather than a raw hue circle is the point: the footer's autonomy-mode markers and the
// `code` role's accent are already on screen, and a full hue sweep would collide with them.

// buildSpinnerStops converts a scheme's spinner colours into the space the blend works in, once per
// theme.
func buildSpinnerStops(palette ...color.Color) []colorful.Color {
	stops := make([]colorful.Color, 0, len(palette))
	for _, c := range palette {
		stop, ok := colorful.MakeColor(c)
		if !ok {
			// Unreachable: MakeColor refuses only a fully transparent colour, and every stop arrives
			// as an opaque "#rrggbb" the scheme package has already validated. It degrades to black
			// instead of panicking because a spinner in the wrong tone is a cosmetic fault, while a
			// panic while building the theme would take the binary down before it draws anything.
			stop = colorful.Color{}
		}
		stops = append(stops, stop)
	}
	return stops
}

// spinnerColor is the frame's foreground: the closed loop through the theme's stops, blended in Oklch.
// BlendOkLch keeps chroma up across the arcs where an sRGB lerp desaturates the midpoints into mud.
// The loop closes — the last stop blends back into the first — so there is no seam at the wrap.
//
// framesPerLoop is how many of the caller's frames one lap spans (framesPerColorLoop) and must be
// positive; frame is never negative (arm zeroes it and a tick only increments it).
//
// A deliberate caveat: this codebase does no terminal-profile detection — quantisation happens
// downstream in colorprofile — so on a 256-colour terminal the gradient steps visibly and on a
// 16-colour one it collapses to a couple of tones. Turning the loop off is the answer for those
// terminals, not a narrower gradient here.
func (th theme) spinnerColor(frame, framesPerLoop int) color.Color {
	// Where this frame sits on the loop, measured in arcs: 0 at the first stop, 1 at the second,
	// len(stops) back at the first. Taking the frame modulo the lap keeps pos below the stop count,
	// so arc indexes a real stop and the remainder is the fraction along the arc leaving it.
	stops := th.spinnerStops
	pos := float64(frame%framesPerLoop) / float64(framesPerLoop) * float64(len(stops))
	arc := int(pos)
	from, to := stops[arc], stops[(arc+1)%len(stops)]
	return lipgloss.Color(from.BlendOkLch(to, pos-float64(arc)).Hex())
}

// spinnerAnim is the animation state carried on the value-copied Model (ADR 0011): plain ints and one flag,
// no RNG handle, no self-referential type. It holds the frame counter — the widget it replaced
// held its own the same way — and the chain bookkeeping beside it: the generation a tick must carry
// to be live ([spinnerAnim.gen]). The chain is the animation's own, not any one caller's, so every
// wait that arms it shares the one guard; whether it should be running at all is the Model's
// question ([Model.spinning]), asked on every tick.
//
// What it animates is not its own: the style and the colour loop are the human's preferences,
// whose one record is the Model's Options.UI (Spinner, SpinnerColor), and every method that paints
// or paces takes the style (and view the colour flag) from the caller, which reads them there. A
// mirror of either here would be a second record a settings apply has to keep in step; reading the
// record at paint is what makes a `/settings` edit move the spinner with no write of its own. The
// zero value is the still, unarmed animation: it schedules nothing until a run arms it (arm).
type spinnerAnim struct {
	frame int // frames elapsed since the chain was armed
	// gen is the tick chain's generation — a Model-lifetime MONOTONIC counter. arm opens a new chain
	// by bumping it and nothing ever resets it: a reset would let the next arm re-open the
	// generation whose last tick is still in flight — a natural completion flushes a held queue into
	// a new Exchange in the same Update, so that tick is in flight by construction — and
	// foldSpinnerTick would accept the stale tick: two chains, 2× spin.
	gen int
	// isLive is whether a tick of the current generation is still in flight — whether the chain is
	// running at all. Every arm sets it, and only a drop of the CURRENT generation clears it
	// (foldSpinnerTick): a stale tick dropped after a re-arm says nothing about the chain that
	// replaced it. Update's tail reads it to arm an idle wait's chain exactly once (busyAfterFold).
	isLive bool
}

// spec resolves a style's animation. An unregistered style — the zero value, or a name this
// build parses but has no animation for — falls back to classic, so the status line always shows
// something moving rather than a blank column where the spinner should be.
func (spinnerAnim) spec(style SpinnerStyle) spinnerSpec {
	if spec, ok := spinnerSpecs[style]; ok {
		return spec
	}
	return spinnerSpecs[SpinnerClassic]
}

// interval is how long style holds one frame — its frame rate, inverted. The tick chain
// re-schedules itself at this period, so a style's rate is its own business.
func (s spinnerAnim) interval(style SpinnerStyle) time.Duration { return s.spec(style).interval }

// glyph is this frame's braille cell(s) under style, pure in [spinnerAnim.frame].
func (s spinnerAnim) glyph(style SpinnerStyle) string { return s.spec(style).glyph(s.frame) }

// safeSpinnerFrames are the font-safe spinner's four frames — a line turning a quarter at a time,
// one ASCII cell each — drawn under EVERY style while the theme's glyph set asks for them
// (glyphSet.asciiSpinner, `ui.glyphs: safe`): the braille block every style draws is the shape a
// thin terminal font lacks first. The style still paces them, each frame held for its interval.
var safeSpinnerFrames = []string{"|", "/", "-", `\`}

// drawn is this frame's glyph as th draws it: the style's own frame, or the safe set's turning line.
// frame is never negative (arm zeroes it and a tick only increments it), so the modulo needs no
// guard.
func (s spinnerAnim) drawn(th theme, style SpinnerStyle) string {
	if th.glyphs.asciiSpinner {
		return safeSpinnerFrames[s.frame%len(safeSpinnerFrames)]
	}
	return s.glyph(style)
}

// starBlinkHalfPeriod is how long the transcript's LIVE STAR holds one phase: ✦ for half a second,
// then a bare cell for half a second (layout.md, "The live star"). It is a wall-clock duration
// rather than a frame count so the blink reads the same under every spinner style — the frame count
// a phase spans is DERIVED from the style's own interval ([spinnerAnim.framesPerBlinkHalf]) instead
// of being re-typed per style.
const starBlinkHalfPeriod = 500 * time.Millisecond

// framesPerBlinkHalf is how many of THIS style's frames one blink phase spans: 5 at classic's
// 10 fps, 6 at snake's 12, 10 at glitter's 20. The floor of one keeps a hypothetical style slower
// than the phase itself blinking — without it the division would round to zero and the star would
// freeze on one glyph — which is the same reasoning framesPerColorLoop's derivation carries.
func (s spinnerAnim) framesPerBlinkHalf(style SpinnerStyle) int {
	return max(1, int(starBlinkHalfPeriod/s.interval(style)))
}

// blink is this frame's phase of the transcript's LIVE STAR — the alternation between ✦ and a bare
// cell that a tool block still holding an open call paints its header glyph from (layout.md, "The
// live star"; [blockState.star]). It is derived from the frame count and nothing else, which is the
// whole point: the transcript carries no timer of its own, so the tick that advances this animation
// is the same tick that flips the star, and a run that is not spinning has a star that is not
// blinking either. A fresh chain starts at the ✦-showing phase — [spinnerAnim.arm] zeroes the
// frame, and the first half-period of frames is the false phase.
func (s spinnerAnim) blink(style SpinnerStyle) bool {
	return (s.frame/s.framesPerBlinkHalf(style))%2 == 1
}

// framesPerColorLoop is how many of THIS style's frames one colour lap spans: 100 at classic's
// 10 fps, 120 at snake's 12, 200 at glitter's 20. Deriving the count from the style's interval is
// what keeps the loop's wall-clock period at spinnerColorPeriod under every style, so selecting a
// faster animation does not speed the colour up with it.
func (s spinnerAnim) framesPerColorLoop(style SpinnerStyle) int {
	return int(spinnerColorPeriod / s.interval(style))
}

// view paints this frame's glyph under style, in th's glyph set ([spinnerAnim.drawn]), for the
// status line and a pop-up's loading row (popupLoading) — coloured by the loop when color is set, on
// the bare field when not — on the theme's spinner field — the status bar's black background, which
// is the pop-up's own surface too. This is the single place the glyph
// animation and the colour loop compose: the two are orthogonal settings, so no style carries a
// colour of its own and nothing here branches on the style to decide one. Uncoloured, the field adds no foreground at all and the
// glyph keeps the terminal's own text colour — byte for byte what the pre-plan spinner rendered
// (TestSpinnerClassicUncolouredIsUnchanged), which is why this branch paints on spinnerBase rather
// than through the status bar's faint grey.
func (s spinnerAnim) view(th theme, style SpinnerStyle, color bool) string {
	if !color {
		return th.spinnerBase.Render(s.drawn(th, style))
	}
	return th.spinnerBase.Foreground(th.spinnerColor(s.frame, s.framesPerColorLoop(style))).Render(s.drawn(th, style))
}

// tinted paints this frame's glyph as [spinnerAnim.view] does — the same glyph, the same colour loop
// when color is set — but on no field of its own: a foreground alone, or the bare glyph uncoloured.
// It is for a surface that is not the status bar's black, the side panel's sub-agent rows, where
// spinnerBase's background would notch the panel's background-free rows and the cursor row's
// selection tone.
func (s spinnerAnim) tinted(th theme, style SpinnerStyle, color bool) string {
	glyph := s.drawn(th, style)
	if !color {
		return glyph
	}
	return lipgloss.NewStyle().Foreground(th.spinnerColor(s.frame, s.framesPerColorLoop(style))).Render(glyph)
}

// safeSpinnerWidth is how many terminal columns each of safeSpinnerFrames occupies: one ASCII cell.
const safeSpinnerWidth = 1

// width is how many terminal columns this style's frame occupies as th draws it
// ([spinnerAnim.drawn]): the style's declared width, or the safe set's one cell. It is the same on
// every frame (TestSpinnerFrameWidth), so a caller can reserve the column once.
func (s spinnerAnim) width(th theme, style SpinnerStyle) int {
	if th.glyphs.asciiSpinner {
		return safeSpinnerWidth
	}
	return s.spec(style).width
}

// arm opens a fresh tick chain: a new generation, back at frame 0, with the first tick scheduled.
// Every return to stateRunning calls it — a submit, an approval decision, an answered question, a
// watched run resuming — and the new generation is what makes a tick still in flight from the
// previous chain inert, so the frame rate cannot double. It takes a pointer because the generation
// bump and the frame reset must land on the Model copy the caller returns — which is also why every
// caller arms in a statement of its own: in `return m, m.spin.arm(…)` the order of the reset and
// the copy of m is unspecified. style paces the first tick ([spinnerAnim.tick]).
func (s *spinnerAnim) arm(style SpinnerStyle) tea.Cmd {
	s.gen++
	s.frame = 0
	s.isLive = true
	return s.tick(style)
}

// tick schedules the next frame of the CURRENT generation, snapshotting it into the Msg so a chain
// the Update loop has since retired identifies itself. It waits style's interval, read afresh on
// every tick, so a style swapped mid-run re-paces the chain from its next frame on.
func (s spinnerAnim) tick(style SpinnerStyle) tea.Cmd {
	gen := s.gen
	return tea.Tick(s.interval(style), func(time.Time) tea.Msg { return spinnerTickMsg{gen: gen} })
}

// spinnerTickMsg advances the spinner one frame. gen names the chain that scheduled it; the
// Update loop drops any tick that does not carry the live generation.
type spinnerTickMsg struct{ gen int }

// foldSpinnerTick folds one frame of the spinner chain: advance the animation and re-arm. The
// live star's repaint on the ticks that flip its blink phase is Update's tail's, not this fold's.
//
// The chain is kept alive only while the Model is spinning ([Model.spinning]), and only for the
// current generation: dropping the tick once spinning stops lets the chain die naturally, and
// dropping a tick from a previous arm means a re-arm (an approval answered, an ask replied to)
// cannot leave two chains running and double the frame rate. Only the current generation's drop
// marks the chain dead (spinnerAnim.isLive): a stale tick's chain was retired by an arm that left a
// live one behind it.
func (m Model) foldSpinnerTick(msg spinnerTickMsg) (tea.Model, tea.Cmd) {
	if msg.gen != m.spin.gen {
		return m, nil
	}
	if !m.spinning() {
		m.spin.isLive = false
		return m, nil
	}
	// The frame the status line spins on is also the LIVE STAR's clock: a block still holding an
	// open call, or a workflow block whose Workflow has not ended, paints its header glyph from this
	// frame's blink phase (layout.md, "The live star"; blockState.star). The repaint that flip needs
	// is carried by the frame key's blink field, which reads the phase only while some header is live
	// (transcript.hasLiveStar), so Update's tail ([Model.settle]) lays out on exactly the tick that
	// FLIPS the phase under a live header — every other tick paints byte-identically, and
	// re-rendering the whole scrollback ten to twenty times a second for an identical result would be
	// work for its own sake, and would put the keep-if-unchanged rule (refreshViewport) between the
	// human and every drag-selection they hold through a turn. A selection spanning a header that
	// DOES flip is dropped, which is that same rule doing its ordinary job on a line that changed.
	m.spin.frame++
	return m, m.spin.tick(m.opts.UI.Spinner)
}

// spinning is the ONE predicate the spinner's tick chain lives by: a tick that lands while it holds
// advances the frame and schedules the next, one that lands while it does not is dropped and the
// chain dies. It holds in the running state — the Turn the status line's spinner narrates — and in
// an idle session that is waiting on something slow (busy.go, [Model.busyWait]), whose status line
// carries the same glyph beside the wait's phrase.
func (m Model) spinning() bool {
	if m.state == stateRunning {
		return true
	}
	_, waiting := m.busyWait()
	return m.state == stateIdle && waiting
}

// liveStarBlink is the live star's phase as the transcript is painted with it ([spinnerAnim.blink]):
// the frame's phase while a Turn runs, and the settled ✦-showing phase in every other state. The star
// says "this call or workflow is still going under the running Turn"; an idle busy wait advances the
// frame for the status line's glyph and must not flip a header the Turn is not driving (layout.md,
// "The live star"). Every reader of the blink — the frame key and the paint — goes through here.
func (m Model) liveStarBlink() bool {
	return m.state == stateRunning && m.spin.blink(m.opts.UI.Spinner)
}

// freshenLiveStar takes the transcript's live-star memo ([transcript.freshenLiveStar]) where the
// frame key is about to read it: Update's tail ([Model.settle]) and the repaint
// ([Model.refreshViewport]), the pointer sites that keep what they write. It asks only while the
// key reads the predicate at all — the blink phase while a Turn runs (liveStarBlink) — so a tick of
// the other phase, or an idle session, walks nothing, and a generation is walked at most once
// however many ticks and key reads it stands under.
func (m *Model) freshenLiveStar() {
	if m.liveStarBlink() {
		m.transcript.freshenLiveStar()
	}
}
