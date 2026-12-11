package tui

import (
	"slices"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/sidepanel"
)

// The side panel's horizontal geometry (ADR 0110, ADR 0111 D7) as one pure value: whether the column
// shows, docks or overlays this frame, how wide it is docked and painted, the chrome around its
// content, and the cells a click or a drag lands on. It is built from the window, the show mode, the
// width setting, whether navigation mode asks for the overlay and the width a full sub-agent row
// needs — never from the Model, and never from the frame's composed rows ([Model.frameSpans]), so a
// width read renders no pane. [Model.panelGeometry] is the one place that asks the cursor whether the
// overlay is wanted; the sidepanel.go and model.go width helpers are delegates of it.

// panelGeometryInput is everything the side panel's horizontal geometry reads. It carries no row
// bound: the rows above the session-name rule are the frame's, and [panelGeometry.cell] takes that
// bound from its caller.
type panelGeometryInput struct {
	// window is the window's width in cells.
	window int
	// show is `ui.side-panel.show`: the mode whose gate floor decides docked or overlayable.
	show domain.SidePanelShow
	// width is `ui.side-panel.width` as configured: resolved for its cells, stated or not for its clamp.
	width domain.SidePanelWidth
	// isOverlaid is whether navigation mode asks for the overlay — the cursor stands in the panel
	// region with the keys its own. The geometry grants it only where the column is overlayable.
	isOverlaid bool
	// fullRowWidth is the content width a full sub-agent row needs ([Model.panelFullSubAgentRowWidth]):
	// the chrome yields cells below it.
	fullRowWidth int
}

// panelGeometry is the side panel's horizontal geometry for one window, setting and overlay state
// ([newPanelGeometry]). Docked, the column takes dockedWidth cells right of the transcript slot;
// overlaid, it is painted paintWidth cells over the slot's right edge while dockedWidth — the one
// width the slot and the frame key read (ADR 0110 D6) — stays 0.
type panelGeometry struct {
	// window is the window's width in cells.
	window int
	// show is the show mode the clamp reads its gate floor from.
	show domain.SidePanelShow
	// isShown reports whether the column docks: the window pays for the show mode's gate floor, the
	// gate's column width and the scroll-bar column ([Model.panelShown]).
	isShown bool
	// isOverlayable reports whether the column can open as the narrow-window overlay: the window is
	// under the gate, and the mode draws the column at all — `off` and the empty mode never do.
	isOverlayable bool
	// isOverlaid reports whether the column is painted as the overlay: asked for and overlayable.
	isOverlaid bool
	// dockedWidth is the docked column's width, its separator included — the configured width clamped
	// to the window ([panelGeometry.clamp]) while it shows, 0 otherwise, the overlay included.
	dockedWidth int
	// paintWidth is the columns the column is painted across, its separator included: the docked
	// width, or under the overlay the configured width clamped to the window alone.
	paintWidth int
	// chrome is the painted column's horizontal chrome around its content ([panelChrome]).
	chrome panelChrome
	// isOverlayGapHung reports whether the overlay's blank column hangs left of the painted column —
	// the window has a column to spare beside it — rather than coming out of its own width
	// ([panelChrome.inset]). The docked column hangs none: the transcript's right gutter and the
	// scroll-bar column already stand between its text and the separator.
	isOverlayGapHung bool
	// contentWidth is the painted column less its chrome, 0 while it is not painted.
	contentWidth int
	// pinX is the window column of a header's pin glyph: the painted column's first content cell.
	pinX int
	// slotWidth is the transcript slot's width: the window less the docked width.
	slotWidth int
}

// newPanelGeometry builds the side panel's geometry from in. The overlay is gated here: an
// overlay asked for on a window the column docks in (or a mode that never draws it) is not granted,
// so the docked column keeps its paint width, no inset and a live grip.
func newPanelGeometry(in panelGeometryInput) panelGeometry {
	least, drawsColumn := sidePanelLeastWindow(in.show)
	geometry := panelGeometry{
		window:        in.window,
		show:          in.show,
		isShown:       drawsColumn && in.window >= least,
		isOverlayable: drawsColumn && in.window < least,
	}
	geometry.isOverlaid = in.isOverlaid && geometry.isOverlayable
	if geometry.isShown {
		geometry.dockedWidth = geometry.clamp(in.width.Resolve(), in.width.IsStated())
	}
	geometry.slotWidth = in.window - geometry.dockedWidth
	geometry.paintWidth = geometry.dockedWidth
	if geometry.isOverlaid {
		geometry.paintWidth = min(in.width.Resolve(), in.window)
	}
	geometry.isOverlayGapHung = geometry.isOverlaid && in.window-geometry.paintWidth >= 1
	geometry.chrome = newPanelChrome(
		geometry.paintWidth,
		geometry.isOverlaid && !geometry.isOverlayGapHung,
		in.fullRowWidth,
	)
	geometry.contentWidth = max(0, geometry.paintWidth-geometry.chrome.left()-geometry.chrome.margin)
	geometry.pinX = in.window - geometry.paintWidth + geometry.chrome.left()
	return geometry
}

// newPanelChrome is the chrome of a column painted width cells wide, with the overlay's blank
// column inside it where hasInset. Where the content holds a full sub-agent row (fullRowWidth) the
// gutter, the margin and the body indent are their full width; narrower, they yield a cell at a
// time before any fact is cut: the right margin first, then the gutter's extra cell, down to the one
// cell the cursor's ▌ stands in, then the body indent, down to nothing.
func newPanelChrome(width int, hasInset bool, fullRowWidth int) panelChrome {
	chrome := panelChrome{gutter: sidePanelGutterWidth, margin: sidePanelMarginWidth, indent: sidePanelBodyIndentWidth}
	if hasInset {
		chrome.inset = 1
	}
	short := fullRowWidth - (width - chrome.left() - chrome.margin)
	marginYield := min(max(0, short), sidePanelMarginWidth)
	chrome.margin -= marginYield
	gutterYield := min(max(0, short-marginYield), sidePanelGutterWidth-sidePanelGutterLeast)
	chrome.gutter -= gutterYield
	chrome.indent -= min(max(0, short-marginYield-gutterYield), sidePanelBodyIndentWidth)
	return chrome
}

// clamp is width held to the docked column's limits in this window (adr-0110-amend-1108 (a)): at
// least [domain.MinSidePanelWidth], at most the window less the transcript it leaves and the
// scroll-bar column. A set width — one the user dragged or wrote — leaves the transcript
// [sidePanelTranscriptLeast]; an unset one leaves the show mode's gate floor
// ([sidePanelTranscriptFloor]), so the default width docks as it did before a width could be set
// narrower than the gate. The docked width and a separator drag, which always clamps as set, read
// it, so the drag stops exactly where the paint does.
func (g panelGeometry) clamp(width int, isSet bool) int {
	least := sidePanelTranscriptLeast
	if !isSet {
		least, _ = sidePanelTranscriptFloor(g.show)
	}
	return min(max(width, domain.MinSidePanelWidth), g.window-least-scrollbarWidth)
}

// onColumn reports whether window column x is within the painted column: right of its left edge,
// the overlay's inset blank excluded, and left of the window's right edge.
func (g panelGeometry) onColumn(x int) bool {
	left := g.window - g.paintWidth + g.chrome.inset
	return g.paintWidth > 0 && x >= left && x < g.window
}

// cell reports whether (x, y) is one of the column's cells: on the painted column ([panelGeometry.onColumn])
// and on a row above slotBottom — the session-name rule's row of the frame the caller reads.
func (g panelGeometry) cell(x, y, slotBottom int) bool {
	return g.onColumn(x) && y >= 0 && y < slotBottom
}

// gripAt answers whether window column x of a press already on the column is its grip — the
// separator or the one cell right of it ([sidePanelGripWidth]), whatever the gutter yields, so the
// lead pin cell is never one — and how far right of the separator it is. The overlay has no grip
// (ADR 0111 D7): the separator belongs to the docked column, and an overlay the window cannot dock
// has no width a drag could set.
func (g panelGeometry) gripAt(x int) (grab int, isGrip bool) {
	grab = x - g.slotWidth
	if g.isOverlaid || grab < 0 || grab >= sidePanelGripWidth {
		return 0, false
	}
	return grab, true
}

// panelFrame is the side panel as one frame paints and walks it: its geometry, the sections painted
// once at the geometry's content width, their layout over the rows above the session-name rule, and
// the stops laid out over that same layout. View builds one per frame and paints the column and the
// cursor's row from it ([Model.sidePanelColumnIn], [Model.panelCursorRowIn]), so the sections are
// painted once a frame and the stops land on the rows the paint put them on. It is built on a
// per-Update copy and never held across Updates (ADR 0011), and its slices are never written after
// [Model.newPanelFrame] returns.
type panelFrame struct {
	// geometry is the horizontal geometry the sections were painted at.
	geometry panelGeometry
	// sections is the shown sections, painted at geometry's content width ([Model.panelSectionsIn]).
	sections []panelSection
	// layout is sections laid out over rows by the overflow rule ([panelLayout]); nil when no section
	// is shown.
	layout []panelLine
	// rows is the column's height: the rows above the session-name rule.
	rows int
	// stops is the column's stops over layout, in paint order ([Model.layPanelStops]).
	stops []panelStop
}

// newPanelFrame builds the side panel's frame at geometry over rows rows — the row bound the caller
// read off the frame it composes (View's belowSlot, or the spans a click chain snapshots). It never
// composes a frame of its own ([Model.frameSpans]), so a width read builds none.
func (m Model) newPanelFrame(geometry panelGeometry, rows int) panelFrame {
	frame := panelFrame{geometry: geometry, sections: m.panelSectionsIn(geometry), rows: rows}
	if len(frame.sections) == 0 {
		return frame
	}
	frame.layout = panelLayout(frame.sections, rows)
	frame.stops = m.layPanelStops(frame.sections, frame.layout)
	return frame
}

// panelHit is what a pointer at one cell of the window lands on in the side panel ([panelFrame.at]):
// whether the cell is one of the column's at all, the grip and how far right of the separator it is,
// whether it is the column a header's pin glyph paints on, and the target a click there follows. The
// zero value is a cell off the column, which the click chain passes on and the pointer shape reads
// past. The click ([Model.handleSidePanelClick]) and the hover ([Model.pointerShapeAt]) both read it,
// so the pointer promises a click exactly where one acts.
type panelHit struct {
	// isCell reports whether the cell is one of the column's ([panelGeometry.cell]): the column
	// claims it whether or not it targets anything, so nothing under it is reached through it.
	isCell bool
	// isGrip reports whether the cell is the column's grip ([panelGeometry.gripAt]): a press there
	// starts a resize drag instead of following the target.
	isGrip bool
	// grab is how far right of the separator the grip cell is: 0 on the separator, 1 right of it.
	grab int
	// isPin reports whether the cell is on the column a header's pin glyph paints on
	// ([panelGeometry.pinX]): a header row resolves to its pin stop there, its title stop elsewhere.
	isPin bool
	// target is what a click on the cell does: the target of the stop spanning its row — on a header
	// row the pin stop's or the title stop's, as isPin says — and nothing on a row no stop spans.
	target panelTarget
}

// at answers what a pointer at window cell (x, y) lands on in this frame. A row resolves through
// the frame's stops: a body row to its stop's target, and a header row — two stops on one row — to
// the stop x falls in: its pin stop on the lead pin glyph's cell, its title stop on every other cell.
func (f panelFrame) at(x, y int) panelHit {
	if !f.geometry.cell(x, y, f.rows) {
		return panelHit{}
	}
	hit := panelHit{isCell: true, isPin: x == f.geometry.pinX}
	hit.grab, hit.isGrip = f.geometry.gripAt(x)
	for _, stop := range f.stops {
		if !stop.spans(y) || (stop.id.isHeader && stop.id.isPin != hit.isPin) {
			continue
		}
		hit.target = stop.target
		break
	}
	return hit
}

// panelSnap is the side panel's horizontal geometry of the frame a pointer gesture was aimed at,
// published onto the pre-gesture snapshot beside its vertical spans ([Model.withFrameSpans]), so the
// click's or the hover's hit-test reads one geometry. It holds the geometry alone, never the painted
// sections: those are painted only once a pointer lands on the column ([Model.panelHitAt]). The zero
// value carries no geometry and derives it on demand ([Model.framedPanelGeometry]). Plain values, so
// it rides the value-copied Model (ADR 0011).
type panelSnap struct {
	// isComposed reports whether geometry was published by [Model.withFrameSpans].
	isComposed bool
	// geometry is the published geometry.
	geometry panelGeometry
}

// framedPanelGeometry is the side panel's geometry of the frame m composes: the one a pointer
// gesture's snapshot carries ([Model.withFrameSpans]), else this frame's ([Model.panelGeometry]).
func (m Model) framedPanelGeometry() panelGeometry {
	if m.panelSnap.isComposed {
		return m.panelSnap.geometry
	}
	return m.panelGeometry()
}

// panelHitAt is the side panel's one hit-test: what a pointer at window cell (x, y) lands on in the
// frame m composes — pre in the click and hover chains, which carries that frame's geometry and row
// bound. The geometry is asked first, so a pointer off the column composes no frame and paints no
// section; only a cell on the column builds the panel frame ([Model.newPanelFrame]) its target
// resolves through.
func (m Model) panelHitAt(x, y int) panelHit {
	geometry := m.framedPanelGeometry()
	if !geometry.onColumn(x) {
		return panelHit{}
	}
	rows := m.frameSpans().slotBottom
	if !geometry.cell(x, y, rows) {
		return panelHit{}
	}
	return m.newPanelFrame(geometry, rows).at(x, y)
}

// panelFrameAs is the side panel's frame with the overlay asked for as isOverlaid says
// ([Model.panelGeometryAs]), over the rows above the session-name rule of the frame m composes. A way
// into the panel region judges its stops by it before any cursor stands there, so no copy of the
// Model has its cursor moved to ask what the column would show. A column that is not painted — `off`,
// the zero UIPrefs' empty mode, or under the gate with the overlay not asked for — is an empty frame:
// no sections painted and no stops.
func (m Model) panelFrameAs(isOverlaid bool) panelFrame {
	geometry := m.panelGeometryAs(isOverlaid)
	if !geometry.isShown && !geometry.isOverlaid {
		return panelFrame{geometry: geometry}
	}
	return m.newPanelFrame(geometry, m.frameSpans().slotBottom)
}

// panelMemo is the side panel's paint memo: every section's body as one frame painted it — changed
// files, tasks, MCP, sub-agents and usage — and the last parse of each of the two section settings,
// so a frame whose inputs did not move walks no write log ([sidepanel.State.ChangedFiles]) and
// repaints no row. A clock tick, a spinner frame or a gauge move repaints the sub-agents or usage
// section only where it changes what the section shows: a sub-agent row's elapsed time as displayed,
// a running row's spinner frame, the usage section's fill.
//
// It is built ONCE, in newModel, and lives behind a pointer on the Model (ADR 0011): every by-value
// copy reaches the one memo, or no frame would ever hit it. What it hands out — painted rows, file
// rows, parsed lists — is never written after it is stored, so a frame may hold it. Every method is
// nil-safe: a nil memo (a bare Model literal, a test's cold reference) answers fresh every time and
// remembers nothing.
//
// Invalidation: the changed-files paint is keyed on every input it reads ([panelFilesKey]) except
// the palette, which no key names; the tasks and MCP paints on their section's derived View, compared
// by value, and the paint inputs every body row reads ([panelPaintKey]) — again all but the palette;
// the sub-agents paint likewise on its rows as they are shown ([panelSubAgentShown]), and the usage
// paint on its View and currency ([panelUsageKey]). A scheme switch and a glyph-set switch clear
// them all ([Model.applyColorScheme], [tellGlyphs]) as they clear the block-paint cache. A parse is
// keyed on its source string.
//
// walks counts the changed-files sections painted afresh over the memo's life, and each other
// section's paint its own ([panelRowsPaint], [panelUsagePaint]) — diagnostics the tests pin the
// reuse on. Nothing in production reads them.
type panelMemo struct {
	files     panelFilesPaint
	hasFiles  bool
	tasks     panelRowsPaint[sidepanel.TaskRow]
	mcp       panelRowsPaint[sidepanel.MCPServerRow]
	subAgents panelRowsPaint[panelSubAgentShown]
	usage     panelUsagePaint
	sections  panelParse[[]domain.SidePanelEntry]
	folded    panelParse[[]domain.SidePanelSection]
	walks     int
}

// panelPaintKey is the paint inputs every section's body rows read beside the rows themselves, the
// palette aside: the content width and chrome the rows are laid out in ([panelGeometry]), the glyph
// set, the width authority and padPrompts they are drawn and measured by, and the spinner style the
// lead cell is sized to ([Model.panelLeadWidth]). Every memoised section's key carries it.
type panelPaintKey struct {
	width      int
	chrome     panelChrome
	glyphs     glyphSet
	measure    widthAuthority
	padPrompts bool
	spinner    SpinnerStyle
}

// panelPaintKeyIn is the paint inputs a section's body rows read at geometry ([panelPaintKey]).
func (m Model) panelPaintKeyIn(geometry panelGeometry) panelPaintKey {
	return panelPaintKey{
		width: geometry.contentWidth, chrome: geometry.chrome,
		glyphs: m.th.glyphs, measure: m.th.measure, padPrompts: m.th.padPrompts,
		spinner: m.opts.UI.Spinner,
	}
}

// panelFilesKey is everything the changed-files section's paint reads ([Model.panelFilesSectionIn])
// but the palette. state is the panel state the rows are walked from: it is replaced copy-on-write
// on every fold ([Model.foldSidePanel]), so a new write is a new pointer, and the memo holds the
// pointer it was keyed on, so that address is never reused by another State while it is the key.
type panelFilesKey struct {
	state      *sidepanel.State
	scope      sidepanel.RunKey
	goneSerial int
	paint      panelPaintKey
	root       workspaceRoot
}

// panelFilesPaint is one memoised changed-files paint: its key, the section and its live rule.
type panelFilesPaint struct {
	key     panelFilesKey
	section panelSection
	isLive  bool
}

// panelRowsPaint is one memoised paint of a section whose body is its derived View's rows, one
// painted row each (tasks, MCP, sub-agents as shown — [panelSubAgentShown]): the View and the paint inputs it was painted under, the section,
// and how many times it was painted afresh. The View is compared by value — rows, summary and live
// rule — so a fold that derives the same rows again hits, and its rows are never written after the
// View is built, so holding them is safe.
type panelRowsPaint[R comparable] struct {
	key     panelPaintKey
	view    sidepanel.View[R]
	section panelSection
	isSet   bool
	paints  int
}

// resolve returns the section painted for view under key: the stored paint when both are the ones
// it was painted under, a fresh one from paint — stored — otherwise.
func (c *panelRowsPaint[R]) resolve(key panelPaintKey, view sidepanel.View[R], paint func() panelSection) panelSection {
	if c.isSet && c.key == key && sameView(c.view, view) {
		return c.section
	}
	c.key, c.view, c.section, c.isSet = key, view, paint(), true
	c.paints++
	return c.section
}

// forget drops the stored paint and keeps the count of fresh paints.
func (c *panelRowsPaint[R]) forget() {
	*c = panelRowsPaint[R]{paints: c.paints}
}

// sameView reports whether two derived Views are equal by value: the same rows in the same order,
// the same summary and the same live rule.
func sameView[R comparable](a, b sidepanel.View[R]) bool {
	return a.Summary == b.Summary && a.IsLive == b.IsLive && slices.Equal(a.Rows, b.Rows)
}

// panelSubAgentShown is one sub-agent row as its painted row shows it ([Model.paintPanelSubAgent]):
// the row reduced to what reaches the paint, so the sub-agents memo compares what the reader sees,
// never the clock. elapsed is the displayed time ([panelElapsed]) — a frame inside the same second
// shows the same string and hits, a second boundary repaints — and fill the displayed percentage.
// isViewed marks the run Run view shows. spinner is the tinted spinner frame the glyph cell draws,
// set only on a running row that is not waiting, so a spinner frame moves the key only while a row
// runs.
type panelSubAgentShown struct {
	name      string
	phase     sidepanel.Phase
	isWaiting bool
	elapsed   string
	fill      int
	isViewed  bool
	spinner   string
}

// panelUsageKey is everything the usage section's paint reads ([Model.panelUsageRows]) but the
// palette: the View compared by value — its fill, its system / tools / history split, its totals,
// summary and live rule, since a cost report moves the split with the fill unchanged — the
// currency its spend is spelled in, and the paint inputs.
type panelUsageKey struct {
	paint    panelPaintKey
	view     sidepanel.UsageView
	currency string
}

// panelUsagePaint is one memoised usage paint: its key, the section, and how many times it was
// painted afresh.
type panelUsagePaint struct {
	key     panelUsageKey
	section panelSection
	isSet   bool
	paints  int
}

// resolve returns the section painted under key: the stored paint when key is the one it was
// painted under, a fresh one from paint — stored — otherwise.
func (c *panelUsagePaint) resolve(key panelUsageKey, paint func() panelSection) panelSection {
	if c.isSet && c.key == key {
		return c.section
	}
	c.key, c.section, c.isSet = key, paint(), true
	c.paints++
	return c.section
}

// forget drops the stored paint and keeps the count of fresh paints.
func (c *panelUsagePaint) forget() {
	*c = panelUsagePaint{paints: c.paints}
}

// panelParse is one memoised parse of a section setting: the source string and what it resolved to.
type panelParse[T any] struct {
	source string
	value  T
	isSet  bool
}

// newPanelMemo returns an empty memo. Production builds exactly one, in newModel.
func newPanelMemo() *panelMemo { return &panelMemo{} }

// filesSection returns the changed-files section painted under key: the stored paint when key is
// the one it was painted under, a fresh one from paint — stored under key — otherwise.
func (p *panelMemo) filesSection(key panelFilesKey, paint func() (panelSection, bool)) (panelSection, bool) {
	if p == nil {
		return paint()
	}
	if p.hasFiles && p.files.key == key {
		return p.files.section, p.files.isLive
	}
	section, isLive := paint()
	p.files, p.hasFiles = panelFilesPaint{key: key, section: section, isLive: isLive}, true
	p.walks++
	return section, isLive
}

// tasksSection returns the tasks section for view painted under key: the stored paint when neither
// moved since it was painted ([panelRowsPaint]), a fresh one from paint — stored — otherwise.
func (p *panelMemo) tasksSection(key panelPaintKey, view sidepanel.View[sidepanel.TaskRow], paint func() panelSection) panelSection {
	if p == nil {
		return paint()
	}
	return p.tasks.resolve(key, view, paint)
}

// mcpSection returns the MCP section for view painted under key, as [panelMemo.tasksSection] does
// the tasks section.
func (p *panelMemo) mcpSection(key panelPaintKey, view sidepanel.View[sidepanel.MCPServerRow], paint func() panelSection) panelSection {
	if p == nil {
		return paint()
	}
	return p.mcp.resolve(key, view, paint)
}

// subAgentsSection returns the sub-agents section for view — its rows as shown — painted under
// key, as [panelMemo.tasksSection] does the tasks section.
func (p *panelMemo) subAgentsSection(key panelPaintKey, view sidepanel.View[panelSubAgentShown], paint func() panelSection) panelSection {
	if p == nil {
		return paint()
	}
	return p.subAgents.resolve(key, view, paint)
}

// usageSection returns the usage section painted under key: the stored paint when key is the one
// it was painted under ([panelUsageKey]), a fresh one from paint — stored — otherwise.
func (p *panelMemo) usageSection(key panelUsageKey, paint func() panelSection) panelSection {
	if p == nil {
		return paint()
	}
	return p.usage.resolve(key, paint)
}

// clear drops every section's paint, for a change no key names: the palette or the glyph set.
func (p *panelMemo) clear() {
	if p == nil {
		return
	}
	p.files, p.hasFiles = panelFilesPaint{}, false
	p.tasks.forget()
	p.mcp.forget()
	p.subAgents.forget()
	p.usage.forget()
}

// sectionEntries returns `ui.side-panel.sections` source resolved by parse: the stored result when
// source is the one it was parsed from, a fresh parse — stored — otherwise.
func (p *panelMemo) sectionEntries(source string, parse func(string) []domain.SidePanelEntry) []domain.SidePanelEntry {
	if p == nil {
		return parse(source)
	}
	return p.sections.resolve(source, parse)
}

// foldedSections returns `ui.side-panel.folded` source resolved by parse, as
// [panelMemo.sectionEntries] does the sections list.
func (p *panelMemo) foldedSections(source string, parse func(string) []domain.SidePanelSection) []domain.SidePanelSection {
	if p == nil {
		return parse(source)
	}
	return p.folded.resolve(source, parse)
}

// resolve returns source's value: the stored one when source is the one it was parsed from, a fresh
// parse — stored — otherwise.
func (c *panelParse[T]) resolve(source string, parse func(string) T) T {
	if c.isSet && c.source == source {
		return c.value
	}
	c.source, c.value, c.isSet = source, parse(source), true
	return c.value
}
