package tui

// ----------------------------------------------------------------------------
// The line-oriented transcript renderer (P2.7 — TUI presentation pass)
// ----------------------------------------------------------------------------
//
// The renderer turns the transcript into the flat slice of physical lines the transcript
// shows. It returns []string (not a joined string) for two reasons: tool results carry
// embedded newlines, so the caller hands the viewport a same-count run of placeholders and
// View draws the window straight from the slice without re-splitting (refreshViewport,
// transcriptBody); and the sticky-header overlay and the mouse both address the paint by
// physical line, which they can only do over the exact lines the frame draws. Every element
// is a single physical line (no embedded newline), so a line index means the same thing to
// the painter, the viewport's scroll state and a click.
//
// The look mirrors layout.md: the last user prompt is a full-width white-on-dark-gray block
// padded by a ▄ half row above and a ▀ half row below; the assistant and tool headers lead with ✦;
// a tool header carries its label — and, over a grouped run, its member count — with the target
// leading a ┝/┕ tree branch beneath it, so a single call and a grouped run share one grammar; one
// blank line separates every block, except where a prompt block's half row stands in for it. Sub-agent depth (Phase 3) indents a whole block by two
// columns per level — the tree-branch and depth-indent primitives are built here now so the
// P3.14 sub-agent renderer extends these seams rather than reworking them.

import (
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/charmbracelet/x/ansi"
)

// userBlock is the line range a single user prompt occupies within the rendered lines: its
// first line index and its physical-line count. The sticky-header overlay treats each as a
// section header that freezes at the top of the viewport while its replies are on screen.
type userBlock struct{ start, count int }

// renderedTranscript is the renderer's output: the physical lines, the line range of every user
// block, and what each line is to a motionless click. The caller follows the tail unless the
// human has scrolled away, overlays the user block owning the top row as a sticky header, and
// resolves a click through targets (model.go).
type renderedTranscript struct {
	lines      []string
	userBlocks []userBlock
	// targets is PARALLEL to lines — one entry per physical line, the zero value for every line
	// that is not part of a block's click surface. It is built in lockstep with line emission by
	// the painter itself and is never re-derived by a second reader: a click resolves against the
	// exact accounting the paint used (ADR 0030's rule, one authority per measurement).
	targets []lineTarget
	// header is the sticky header the PAINT itself owns, as the lines it occupies at the top of the
	// slice: the three-row breadcrumb band of a paint rooted at one run, plus the blank spacer
	// beneath it (transcript.setRoot), and the zero value — count 0 — for the ordinary whole-transcript paint,
	// whose sticky headers are the user blocks beside it. The overlay is one mechanism either way
	// (Model.stickyHeaderSpan): a header is content lines frozen at the top of the viewport, and
	// this only says WHICH lines without asking the offset.
	header userBlock
	// cells is PARALLEL to lines where it is set: each line's width in the VIEWPORT WIDGET's
	// measure (widgetWidth), as its block stored it when the block was painted
	// ([blockPaint.cells]), and unmeasured (-1) for every line no block measured — a separator, the
	// breadcrumb, the rooted prompt, the streaming preview. reserveWidgetCells reads a stored width
	// instead of measuring the line again and measures an unmeasured one exactly as it always did,
	// so a hand-built transcript that sets no cells at all is reserved as before.
	cells []int
	// pads is PARALLEL to lines: true on each ▄/▀ half row padding a sent prompt block
	// ([lineMark.pad]), false everywhere else. It is built in the same loop as targets and moved
	// with them, so a reader asking "is this row a half row" reads the paint's own answer.
	pads []bool
	// padSeps is PARALLEL to lines: on a half row that STANDS IN for a separator, the rail depth
	// of that separator — the join railJoin drew there before the half row took its place — and -1
	// on every other row, an added half row included. It is recorded where the placement is
	// decided (appendJoined), so a copy reads the separator's own depth rather than guessing it
	// from the rows around it ([padRows.copyText]).
	padSeps []int
	// index is the paint's block-to-row index (adr-0040-amend-1210): one [paintedSegment] per block
	// or other segment renderView laid down, in row order, which with header partitions lines. It is
	// built in the same calls that append the rows it names (appendJoined) and, like userBlocks and
	// header, moved and stretched by reserveWidgetCells; a paint that builds it afresh always hands a
	// fresh slice, so no Model copy appends to another's (ADR 0011).
	//
	// It is also where a stream-only repaint splices ([Model.splicedPaint]): when the index's last
	// segment is the live buffer's preview, everything above that segment's own rows — the separator
	// above it included — is a function of the settled transcript alone, so a pure append keeps it
	// and re-renders the preview ([transcript.renderPreview]).
	index []paintedSegment
	// partial says the paint laid only the transcript's tail window ([transcript.tailView]): its rows
	// are the full paint's suffix from the first tail block's first row, and nothing above that row
	// is laid. A full paint is never partial. Like every other field it is carried through
	// reserveWidgetCells and a stream-only splice ([Model.splicedPaint]), which rebuild the struct
	// field by field.
	partial bool
	// stickyPrompt is the user prompt a partial paint hands the sticky-header path: the last prompt
	// above the tail, painted on its own, which owns the top visible row whenever no prompt of the
	// tail does ([Model.stickyHeaderSpan]). The zero value on every full paint, and on a partial one
	// with no prompt above its tail.
	stickyPrompt handedPrompt
	// unlaidRows is a partial paint's estimate of the rows the full paint lays above its tail: the
	// blocks above the tail times the rows-per-block average of the blocks it laid. 0 on every full
	// paint. Carried like partial, and read by the scroll bar alone ([Model.renderScrollbar]).
	unlaidRows int
}

// handedPrompt is one user prompt block's rows painted apart from the paint's own lines: its lines,
// their click map and their half rows, as the full walk would lay them for the block
// ([eachBlockRow]). A partial paint hands one to the sticky-header path
// (renderedTranscript.stickyPrompt) so the prompt that owns the top row is drawn, addressed and
// hovered exactly as a full paint's, without laying the blocks between it and the tail.
type handedPrompt struct {
	lines   []string
	targets []lineTarget
	pads    []bool
}

// reserved is p held to the widget width limit by the reserve's own rule
// ([renderedTranscript.reserveWidgetCells]), so the handed rows break where the full paint's rows of
// the same block do.
func (p handedPrompt) reserved(limit int) handedPrompt {
	if len(p.lines) == 0 {
		return p
	}
	r := renderedTranscript{lines: p.lines, targets: p.targets, pads: p.pads}.reserveWidgetCells(limit)
	return handedPrompt{lines: r.lines, targets: r.targets, pads: r.pads}
}

// blockPaint is one painted block: its physical lines and, parallel to them, what each line is to
// a click. A block painter says WHAT each of its lines is and WHICH of its own entries owns it;
// [transcript.renderView] alone resolves that to an entry index as it lays the block into the
// transcript — which is why no painter needs to know where in the entry list it sits.
//
// The two slices are grown only through [blockPaint.add], [blockPaint.addFor] and
// [blockPaint.join], so they cannot drift out of lockstep: every line that is appended is marked in
// the same call that appends it.
type blockPaint struct {
	lines   []string
	targets []lineMark
	// cells is nil, or PARALLEL to lines: each line's width in the viewport widget's measure
	// (widgetWidth), or -1 where the line was not measured. It is filled once, when a cacheable
	// block is painted ([transcript.paintBlock], [measuredCells]), so a repaint served from the
	// cache hands reserveWidgetCells the widths the paint already knows instead of re-measuring
	// every line of the scrollback. A width is a fact about the line alone — never a verdict
	// against one limit — so it stays true for any viewport width the same paint is shown at; the
	// one exception is a row the stored break cut ([blockPaint.brokenAt]), which carries the
	// columns the cut gave it — at most the limit it was cut at — rather than a measure of its own.
	cells []int
}

// plainPaint is the paint of a block that carries no click surface at all — an assistant answer, a
// note, a start-up box. Everything the renderer emits that can
// never be toggled goes through here, so "no target" is stated once rather than spelled out at each
// producer. The two kinds that CAN be toggled — a tool block, and a prompt tall enough to collapse —
// mark their own lines as they emit them.
func plainPaint(lines []string) blockPaint {
	return blockPaint{lines: lines, targets: make([]lineMark, len(lines))}
}

// add appends lines that all carry the same target kind and belong to the block's HEAD — the shape
// every painter but the grouped one draws. A WRAPPED header is the reason it takes a slice rather
// than a line: every physical line a header occupies is part of the same click surface (layout.md —
// the click lands on the header, not on its first row), and the same holds for a remainder marker
// narrow enough to wrap.
func (p *blockPaint) add(lines []string, kind targetKind) {
	p.addFor(0, lines, kind)
}

// addFor appends lines belonging to the block's member'th entry — [blockPaint.add] with the offset
// said out loud, for the one painter whose lines do not all belong to its head (renderSuperGroup).
// It exists rather than a stamping pass over finished lines because the lines and their marks have
// to be one act (ADR 0030): a second walk deriving whose row is whose would be a second accounting,
// and the two would part company the first time the member shape changed.
func (p *blockPaint) addFor(member int, lines []string, kind targetKind) {
	p.lines = append(p.lines, lines...)
	for range lines {
		p.targets = append(p.targets, lineMark{kind: kind, member: member})
	}
	p.padCells()
}

// addPad appends one half row padding a sent prompt block (renderUserBlock), marked with the
// block's own kind so the block stays one click surface, and flagged as a pad ([lineMark.pad]) so
// the renderer can let it stand in for a separator.
func (p *blockPaint) addPad(line string, kind targetKind) {
	p.lines = append(p.lines, line)
	p.targets = append(p.targets, lineMark{kind: kind, pad: true})
	p.padCells()
}

// addStage appends one stage row of a workflow block, marked as that stage's own surface
// ([targetStage]) on the block's head: the row and its mark are one act here as in addFor.
func (p *blockPaint) addStage(stage int, lines []string) {
	p.lines = append(p.lines, lines...)
	for range lines {
		p.targets = append(p.targets, lineMark{kind: targetStage, stage: stage})
	}
	p.padCells()
}

// join appends another paint whole — its lines and its own target marks — so a block composed of
// sub-paints (a tool block of one branch or of many) keeps their marks without re-deriving them.
func (p *blockPaint) join(q blockPaint) {
	if q.cells != nil && p.cells == nil {
		p.cells = make([]int, len(p.lines), len(p.lines)+len(q.lines))
		for i := range p.cells {
			p.cells[i] = -1
		}
	}
	p.lines = append(p.lines, q.lines...)
	p.targets = append(p.targets, q.targets...)
	if p.cells != nil {
		p.cells = append(p.cells, q.cells...)
		p.padCells()
	}
}

// padCells keeps a measured paint's cells in lockstep with its lines: every line appended since the
// last measure is unmeasured (-1), which reserveWidgetCells answers by measuring it as it always
// did. A paint with no cells stays without them.
func (p *blockPaint) padCells() {
	for p.cells != nil && len(p.cells) < len(p.lines) {
		p.cells = append(p.cells, -1)
	}
}

// railed frames the paint for its sub-agent depth (railLines) while carrying its target marks
// through untouched: the rail prefixes each line in place and adds none, so the marks stay in
// lockstep with the lines they belong to.
//
// A measured paint stays measured: the rail changes every line it prefixes, so each line the paint
// had a width for is measured again as railed, and a line it had none for stays unmeasured.
func (p blockPaint) railed(th theme, depth int) blockPaint {
	lines := railLines(th, p.lines, depth)
	var cells []int
	if p.cells != nil {
		cells = make([]int, len(p.cells))
		for i, c := range p.cells {
			cells[i] = -1
			if c >= 0 && i < len(lines) {
				cells[i] = widgetWidth(lines[i])
			}
		}
	}
	return blockPaint{lines: lines, targets: p.targets, cells: cells}
}

// retargeted restates what a click on this paint's already-marked lines MEANS, leaving the lines
// and the member offsets exactly as the painter emitted them. It is the one place a block is laid
// down somewhere its painter does not know about: the run view's task row, which is the ordinary
// user block — so it folds by the ordinary rule — but whose fold is the VIEW's state and not the
// head entry's block state (transcript.setTaskExpanded, renderView's rooted opening).
//
// A line the painter left unmarked stays unmarked: this re-labels a click surface, it never grows
// one, so the lockstep [blockPaint.addFor] exists to protect is untouched — what moves is the
// meaning of a mark, which is a fact about where the block was placed rather than about how it was
// drawn.
func (p blockPaint) retargeted(kind targetKind) blockPaint {
	marks := make([]lineMark, len(p.targets))
	for i, mark := range p.targets {
		if mark.kind != targetNone {
			mark.kind = kind
		}
		marks[i] = mark
	}
	return blockPaint{lines: p.lines, targets: marks, cells: p.cells}
}

// eachBlockRow hands row each of block's own lines as the paint lays it down: the line, its click
// target resolved against head (the block's first entry), its stored widget width (-1 where the
// block measured none) and whether it is a prompt's half row. It is the one statement of how a
// block's rows enter the paint, shared by the whole walk ([transcript.renderView]) and the preview
// spliced alone ([transcript.renderPreview]), so the two lay identical rows.
//
// The line and its mark are handed over TOGETHER, and the mark is read defensively, so the map is
// exactly as long as the lines whatever a painter handed over. That length is the mouse's whole
// safety: a target index that outlived its line is a click toggling some other block, on a path
// where the alternative to a rule is a panic mid-repaint.
func eachBlockRow(head int, block blockPaint, row func(ln string, target lineTarget, cell int, pad bool)) {
	for i, ln := range block.lines {
		target := lineTarget{}
		if i < len(block.targets) && block.targets[i].kind != targetNone {
			mark := block.targets[i]
			target = lineTarget{kind: mark.kind, entry: head + mark.member, stage: mark.stage}
		}
		cell := -1
		if i < len(block.cells) {
			cell = block.cells[i]
		}
		row(ln, target, cell, i < len(block.targets) && block.targets[i].pad)
	}
}

// renderView renders the committed entries plus any in-progress assistant buffer into the
// viewport's lines, recording the line range of every user block. Blocks are separated by one
// line (layout.md), railed at the depth the two blocks share so a sub-agent run's frame is
// continuous through its separators (railSpacer) — except beside a padded prompt block, whose ▄/▀
// half row stands in for the separator it would have had (renderUserBlock), and is simply added
// where there was none: the transcript's top and bottom, under the run view's header, and the ▄ of
// the lower of two adjacent padded blocks.
//
// The in-progress buffer is painted by the SAME rules as a committed block of its depth
// (transcript.pendingDepth): railed where it was streamed, and elided outright while it streams
// inside a collapsed run (insideCollapsedRun) — there the head already blinks and carries the live
// gist, and the status line names the delegate.
//
// blink is this frame's phase of the live star ([spinnerAnim.blink], as [Model.liveStarBlink] gates
// it to a running Turn): it reaches only the header
// glyph of a block that still holds an open call, and every other line of the transcript paints
// identically at either phase. It is a PARAMETER rather than transcript state because the phase
// belongs to the frame being drawn and not to the scrollback — the same entries painted a tick
// later are the same entries (ADR 0011: the Model is copied by value, and the renderer stays a
// pure function of what it is handed).
//
// backHint is the wording the rooted paint's breadcrumb advertises for esc, and is a PARAMETER for
// the same reason blink is: whether esc leaves the view or answers a pane standing inside it is a
// fact about the frame ([Model.backHint]), not about the scrollback. A caller with no frame hands
// the plain [breadcrumbHint]; empty paints the trail with no hint at all (breadcrumbRow).
//
// What this reads of the transcript — entries, the live buffer, root and the fold preferences — is
// under [transcript.generation] and, for a pure append to the live buffer, [transcript.streamGen]:
// every writer of those fields bumps one of the two, and the Update tail repaints on the bump
// ([Model.settle], [frameKey]). A new field read here is a field whose writers must touch.
//
// When the preview is the LAST block the paint lays down, the paint's index ends in the preview's
// segment (renderedTranscript.index): a bump of streamGen alone moves only that segment's rows, so
// the repaint re-renders them ([transcript.renderPreview]) onto the rows above instead of calling
// this ([Model.splicedPaint]).
func (t *transcript) renderView(th theme, width int, blink bool, backHint string) renderedTranscript {
	return t.paintView(th, width, blink, backHint, nil, fromFirstHead)
}

// relayView is [transcript.renderView] laid against the paint on screen (adr-0040-amend-1210): the
// walk is the same and keys every block, but a block whose key is the one base recorded for its head
// keeps the rows base holds for it — copied, never drawn and never looked up in the cache — and only
// the blocks whose key moved, the separators beside them and every segment no block key names (the
// rooted header and prompt, the preview) are laid again. A block of a kind the cache never stores
// counts as moved whenever the generation did (base.generationMoved), since its content changes in
// place under an unmoved key (paintcache.go, entryKindRules.cacheable).
//
// Its rows are held to the widget width by the caller's reserve as renderView's are, and the result
// is byte-identical to that full paint's: a kept row is a row the same reserve already left in place
// (heldCell), so the reserve has nothing to break or measure on it. The caller vouches that base was
// laid under the same layout inputs, root and stage, and that no cut has been made since
// ([Model.relayBase]); a stage view is never re-laid this way.
func (t *transcript) relayView(th theme, width int, blink bool, backHint string, base relayBase) renderedTranscript {
	return t.paintView(th, width, blink, backHint, &base, fromFirstHead)
}

// tailMarginRows is how many rows past the window's height [transcript.tailView] covers, so a short
// scroll up from the tail still finds laid rows above the window.
const tailMarginRows = 48

// walkHead is one block head of the full walk as [transcript.walkHeads] enumerates it: the block's
// first entry, and whether the block is a user prompt (a sticky-header section).
type walkHead struct {
	head   int
	isUser bool
}

// tailView is [transcript.renderView] for a view following the tail: it lays only the blocks whose
// rows cover rows — the window's height — plus [tailMarginRows], taken from the end, and marks the
// paint partial (renderedTranscript.partial). Its rows are the full paint's suffix from the first
// tail block's first row, the separator before that block excluded, with the index rebased to row 0
// ([transcript.paintView] walked from that head). A preview the full walk lays between the block
// above the tail and the tail's first block is laid with them: the tail then opens one block
// higher, so the preview keeps its place and is never laid twice.
//
// The user prompt last above the tail is painted on its own, into the cache, and handed to the
// sticky-header path (renderedTranscript.stickyPrompt): it owns the top visible row whenever no
// prompt of the tail does, and the blocks between it and the tail are never laid for it. The rows
// above the tail are estimated, never drawn (renderedTranscript.unlaidRows), for the scroll bar.
//
// It takes the full paint — not partial — where a tail is no saving or cannot be stated as a
// suffix: a nil cache, a tail that reaches the first block, and a rooted or stage view, whose
// header band and rooted prompt sit above the first block. The block heads are enumerated by a
// head walk ([transcript.walkHeads]) that draws nothing, and the cache's row and segment counts
// are left at the last full paint's, so the paint that completes this one is allocated once at
// full size ([paintCache.keepSizes]).
func (t *transcript) tailView(th theme, width int, blink bool, backHint string, rows int) renderedTranscript {
	root := t.paintRoot()
	if t.paints == nil || root.rooted() {
		return t.renderView(th, width, blink, backHint)
	}
	if width < 1 {
		width = 1 // the clamp paintView makes, so the keys asked here are the ones it lays under
	}
	heads := t.walkHeads(width, blink, root)
	first := t.tailStart(th, width, blink, root, heads, rows+tailMarginRows)
	if first == 0 {
		return t.renderView(th, width, blink, backHint)
	}
	segments, laidRows := t.paints.sizes()
	paint := t.paintView(th, width, blink, backHint, nil, heads[first].head)
	t.paints.keepSizes(segments, laidRows)
	paint.partial = true
	paint.stickyPrompt = t.handPrompt(th, width, blink, root, heads[:first])
	paint.unlaidRows = first * len(paint.lines) / max(1, len(heads)-first)
	return paint
}

// walkHeads is every block head the full walk reaches over root, in walk order: the walk's own
// step ([transcript.paintView] — a superseded attempt stepped over whole, every other block
// resolved and stepped past), without drawing or keying a block.
func (t *transcript) walkHeads(width int, blink bool, root paintRoot) []walkHead {
	var heads []walkHead
	var records []paintInput
	retired := retiredAttempts(t.entries)
	for i := root.first; i < root.last; {
		if retired[i] {
			i += 1 + subAgentSpan(t.entries, i)
			continue
		}
		block := t.resolveBlock(i, root.painted(&t.entries[i]), width, blink, root, records)
		records = block.ins
		heads = append(heads, walkHead{head: i, isUser: block.isUser})
		i = block.next
	}
	return heads
}

// tailStart is the index into heads of the first block the tail lays: blocks taken from the end,
// each painted through the cache ([transcript.paintHead]), until their own rows reach need. The
// separators between them are not counted, so the tail covers at least need rows. A preview the
// full walk lays just above that block — after the head before it — takes that head in too
// ([transcript.tailView]). 0 means the tail reaches the first block.
func (t *transcript) tailStart(th theme, width int, blink bool, root paintRoot, heads []walkHead, need int) int {
	var records []paintInput
	covered, k := 0, len(heads)
	for k > 0 && covered < need {
		k--
		var block blockPaint
		block, records = t.paintHead(th, width, blink, root, heads[k].head, records)
		covered += len(block.lines)
	}
	if at := t.previewAt(root); k > 0 && k < len(heads) && heads[k-1].head < at && at <= heads[k].head {
		k--
	}
	return k
}

// handPrompt is the last user prompt of above painted on its own through the cache, as the rows
// the full walk lays for it ([eachBlockRow]), and the zero value where above holds none.
func (t *transcript) handPrompt(th theme, width int, blink bool, root paintRoot, above []walkHead) handedPrompt {
	for i := len(above) - 1; i >= 0; i-- {
		if !above[i].isUser {
			continue
		}
		block, _ := t.paintHead(th, width, blink, root, above[i].head, nil)
		var p handedPrompt
		eachBlockRow(above[i].head, block, func(ln string, target lineTarget, _ int, pad bool) {
			p.lines = append(p.lines, ln)
			p.targets = append(p.targets, target)
			p.pads = append(p.pads, pad)
		})
		return p
	}
	return handedPrompt{}
}

// paintHead is the paint of the block headed at head, served from or stored into the cache under
// the key the full walk asks for it ([transcript.paintBlock]), so the walk that lays the block next
// finds it there. records is the walk's record buffer, handed back for the next block
// ([transcript.resolveBlock]).
func (t *transcript) paintHead(th theme, width int, blink bool, root paintRoot, head int,
	records []paintInput) (blockPaint, []paintInput) {
	block := t.resolveBlock(head, root.painted(&t.entries[head]), width, blink, root, records)
	key := block.key(th, width, blink, root)
	return t.paintBlock(head, key, func() blockPaint { return block.draw(th) }), block.ins
}

// heldCell is the widget width a row [transcript.relayView] keeps from the paint on screen carries
// (renderedTranscript.cells): that paint was already held to the widget width by reserveWidgetCells,
// so the row fits by construction. It is a bound in the measure's place — as a row the stored break
// cut carries the columns the cut gave it ([blockPaint.cells]) — and it tells the reserve there is
// nothing to measure or break on the row.
const heldCell = 0

// relayBase is the paint on screen an incremental repaint is laid against ([transcript.relayView]):
// its lines, click map, half rows and stood-in separators after the reserve, and the block-to-row
// index over them, read in row order as the walk reaches each block's head.
type relayBase struct {
	paint renderedTranscript
	// generationMoved says the transcript generation moved since base was laid, so a block of a kind
	// the cache never stores is laid again even under its old key.
	generationMoved bool
	// next is the first segment of base's index the walk has not passed yet.
	next int
}

// match returns base's segment for the walk block headed at entry head, and nil where base laid no
// block there — the block is new, or base is nil. Block heads rise through the index, so the segments
// it passes on the way — blocks the walk no longer lays (a retired attempt, a span a fold elided) and
// segments no key names — are never matched again.
func (b *relayBase) match(head int) *paintedSegment {
	if b == nil {
		return nil
	}
	for ; b.next < len(b.paint.index); b.next++ {
		seg := &b.paint.index[b.next]
		if seg.kind != segmentBlock || seg.head < head {
			continue
		}
		if seg.head == head {
			b.next++
			return seg
		}
		return nil
	}
	return nil
}

// holds reports whether the block base laid as from may keep its rows under key: from was laid
// under that very key, and — for a kind the cache never stores — the generation has not moved.
func (b *relayBase) holds(from *paintedSegment, key paintKey) bool {
	return from != nil && from.key == key && (key.kind.cacheable() || !b.generationMoved)
}

// fromFirstHead is the start [transcript.renderView] and [transcript.relayView] hand
// [transcript.paintView]: below every window's first head, so the clamp there lifts it to the root's
// own first head and the walk lays the whole window. No caller computes the root.
const fromFirstHead = 0

// paintView is the walk [transcript.renderView] and [transcript.relayView] share: base is nil for
// the full paint, and otherwise the paint on screen whose rows a block with an unmoved key keeps.
//
// from is the block head the walk starts at, clamped into the window the paint covers: at or below
// the root's first head ([fromFirstHead]) the walk is the full paint, the rooted header and prompt
// included. From a later head k it lays the full walk's suffix from block k's first row and nothing
// above it — no rooted header or prompt, no preview the full walk lays before block k, and no
// separator before block k, since a seam belongs to neither block and the block above it is not
// laid. The rows and the index start at 0 there, and the one record of that missing seam — the
// separator depth a half row opening block k would stand in for (renderedTranscript.padSeps), and
// the joinFrom of block k's segment — is the walk's opening value rather than the full walk's. A
// head is a block's first entry as the full walk reaches it: an index inside a folded run or a
// collapsed span is not one. A stage view lays its item rows whole and reads no from.
func (t *transcript) paintView(th theme, width int, blink bool, backHint string, base *relayBase, from int) renderedTranscript {
	if width < 1 {
		width = 1
	}
	// What this paint covers, asked once: the whole list, or the one run a view is open on
	// ([paintRoot]). Everything below reads the answer instead of the root itself, so the bounds the
	// walk keeps and the depth its rows are rebased by cannot come to disagree.
	root := t.paintRoot()
	// start is the head the walk lays first; suffix says it is not the window's first, so what the
	// full walk lays above block start is left out. A stage view's walk is its own (paintStage).
	start := min(max(from, root.first), root.last)
	suffix := start > root.first && !root.stage.isStage()
	// The row slices, sized at the rows the last paint laid ([paintCache.rowCap]) so a repaint
	// allocates each once rather than regrowing it as the walk appends.
	rowCap := t.paints.rowCap()
	lines := make([]string, 0, rowCap)
	targets := make([]lineTarget, 0, rowCap)
	// the widget widths the painted blocks stored, -1 where none did (renderedTranscript.cells)
	cells := make([]int, 0, rowCap)
	pads := make([]bool, 0, rowCap) // the prompt blocks' half rows (renderedTranscript.pads)
	// the depth of the separator each half row stands in for, -1 elsewhere (renderedTranscript.padSeps)
	padSeps := make([]int, 0, rowCap)
	var userBlocks []userBlock
	var header userBlock
	var index []paintedSegment // the block-to-row index (renderedTranscript.index)
	if n := t.paints.indexCap(); n > 0 {
		index = make([]paintedSegment, 0, n)
	}

	// prevBlockDepth is the depth of the block appended last — the left half of the next spacer's
	// join. It is deliberately per-APPENDED-BLOCK rather than per-entry: an OPEN delegation's head
	// is appended at its own depth and then hands the join the depth of the span that follows it,
	// and a spacer's rail follows the blocks it actually sits between rather than the entries the
	// walk has passed.
	prevBlockDepth := 0
	// copyHeld appends the rows span of base's paint as they stand: kept rows the reserve already
	// held to the widget width, so each carries heldCell rather than a measure.
	copyHeld := func(span userBlock) {
		end := span.start + span.count
		lines = append(lines, base.paint.lines[span.start:end]...)
		targets = append(targets, base.paint.targets[span.start:end]...)
		pads = append(pads, base.paint.pads[span.start:end]...)
		padSeps = append(padSeps, base.paint.padSeps[span.start:end]...)
		for range span.count {
			cells = append(cells, heldCell)
		}
	}
	// openSegment lays the seam above the segment seg names — the separator row, or the half row
	// that stands in for it — and records it on seg, then hands back the row whose half row stands
	// in, -1 where none does; closeSegment writes that row's stood-in depth once the segment's own
	// rows are down. opensOnPad says the segment's first row is a half row.
	//
	// The separator is what stands BETWEEN two blocks, so the header's own rows do not earn one:
	// a rooted paint has already laid its blank spacer down, and a railed spacer on top of it
	// would open the view with two blank rows. Outside a view header.count is 0 and this is the
	// `len(lines) > 0` it has always been.
	//
	// A padded prompt block's half row stands in for the separator on the side it pads: a block
	// that opens on one, or follows one, gets no blank row beside it. The ┊ closer is the one
	// separator that is never stood in for — it is a mark, not a gap (railJoin) — though no
	// prompt block is placed with closes set today.
	//
	// Where a half row stands in, the depth of the separator it replaced is recorded on it
	// (padSeps): the upper block's ▀ where there is one, since at a seam between two padded
	// blocks it is the one stand-in and the lower ▄ the added row, and otherwise this block's ▄.
	openSegment := func(seg *paintedSegment, opensOnPad bool, from *paintedSegment) int {
		seg.sep = userBlock{start: len(lines)}
		seg.joinFrom = prevBlockDepth
		if len(lines) <= header.count {
			return -1
		}
		followsPad := len(pads) > 0 && pads[len(pads)-1]
		closer := seg.closes && prevBlockDepth > seg.depth
		switch {
		case closer || !(opensOnPad || followsPad):
			if from != nil && from.sep.count > 0 && from.joinFrom == seg.joinFrom &&
				from.depth == seg.depth && from.closes == seg.closes {
				copyHeld(from.sep)
				seg.sep.count = from.sep.count
				return -1
			}
			lines = append(lines, railJoin(th, prevBlockDepth, seg.depth, seg.closes))
			targets = append(targets, lineTarget{}) // a separator belongs to neither block
			cells = append(cells, -1)
			pads = append(pads, false)
			padSeps = append(padSeps, -1)
			seg.sep.count = 1
			return -1
		case followsPad:
			return len(lines) - 1
		default:
			return len(lines)
		}
	}
	closeSegment := func(standIn, depth int) {
		if standIn >= 0 && standIn < len(padSeps) {
			padSeps[standIn] = min(prevBlockDepth, depth) // railJoin's spacer depth: no closer is stood in for
		}
		prevBlockDepth = depth
	}

	// head is the index into t.entries of the block's FIRST entry — the one a click on the block
	// toggles wherever the block has a single state, and the base the painter's per-line member
	// offsets are added to where it does not (a grouped run, whose members each own their state).
	// It is spent only on the lines the block itself marked as a click surface, so a block that
	// marks none — every kind but a tool block — may pass whatever index it sits at.
	//
	// closes says what the seam above this block IS where the walk is climbing out of a delegation's
	// span: the ┊ closing that span when another grouped sub-agent follows it, and the ordinary railed
	// spacer when nothing of the list does — the spec draws no closer after a group's last member, a
	// group of one's lone delegation included, which has no list to resume (docs/layout/tool-layout.md, "Grouped
	// Sub-agents"). Only the block being placed knows which, so the answer rides the block
	// [transcript.resolveBlock] resolved; the streaming preview, which resumes no list, answers no.
	//
	// Every call is one segment of the block-to-row index (renderedTranscript.index): kind and key
	// say what laid it — key only for a block of the walk — and the call records the separator row it
	// laid above the block, if any, the block's own rows and the seam railJoin read.
	//
	// from is base's segment for the same block, nil where there is none: a separator it laid at the
	// very seam this one joins — the same depths, the same closer — is a row railJoin would draw again
	// byte for byte, so it is copied instead. seg arrives with its kind, head, key, depth and closes;
	// the seam fills the rest.
	appendJoined := func(seg paintedSegment, isUser bool, block blockPaint, from *paintedSegment) {
		opensOnPad := len(block.targets) > 0 && block.targets[0].pad
		standIn := openSegment(&seg, opensOnPad, from)
		// A ROOTED paint registers none, whatever it is laying down: inside a view the breadcrumb is
		// the only sticky header there is (header, above), and a user row that claimed the slot would
		// freeze the child's task — or a message sent to it — over the child's own output.
		if isUser && !root.rooted() {
			userBlocks = append(userBlocks, userBlock{start: len(lines), count: len(block.lines)})
		}
		seg.rows = userBlock{start: len(lines), count: len(block.lines)}
		index = append(index, seg)
		eachBlockRow(seg.head, block, func(ln string, target lineTarget, cell int, pad bool) {
			lines = append(lines, ln)
			targets = append(targets, target)
			cells = append(cells, cell)
			pads = append(pads, pad)
			padSeps = append(padSeps, -1)
		})
		closeSegment(standIn, seg.depth)
	}
	// appendHeld is appendJoined for a block relayView keeps: its rows are from's, copied out of
	// base as the reserve left them. A half row's stood-in separator is the one fact on them a seam
	// wrote rather than the block, so the two rows a seam may write — the block's first and last —
	// are cleared, and this seam and the next write them again as a full walk would.
	appendHeld := func(seg paintedSegment, isUser bool, from *paintedSegment) {
		rows := from.rows
		opensOnPad := rows.count > 0 && base.paint.pads[rows.start]
		standIn := openSegment(&seg, opensOnPad, from)
		if isUser && !root.rooted() {
			userBlocks = append(userBlocks, userBlock{start: len(lines), count: rows.count})
		}
		seg.rows = userBlock{start: len(lines), count: rows.count}
		index = append(index, seg)
		copyHeld(rows)
		if rows.count > 0 {
			padSeps[seg.rows.start] = -1
			padSeps[seg.rows.start+rows.count-1] = -1
		}
		closeSegment(standIn, seg.depth)
	}

	// Drop memoised paints for entries the transcript no longer has (paintcache.go). It runs
	// before the loop so a render never reads a row about a block that is gone.
	t.paints.prune(len(t.entries))

	// A rooted paint opens with two things of its own before the walk lays a single entry down: the
	// breadcrumb naming the way back up, and the prompt the run was handed, painted as the user row
	// it is — a child's conversation opens with what it was asked, exactly as the human's own does.
	// Both are read off the one entry a rooted paint never paints: the head, which has become the
	// header itself (ADR 0063).
	//
	// The prompt is the head's retained task and goes through the ordinary entry painter, so a task
	// too tall for the block folds under the very rule a human's own long prompt folds under — and
	// what that rule paints is a see-more marker, which must therefore open what it counts.
	//
	// Its rows are marked for the HEAD, the one entry a rooted paint never lays down as a block, and
	// the mark is retargeted to targetTask: activating one flips the view's own fold of the task
	// (entry.taskExpanded, [transcript.setTaskExpanded]) and nothing else. It cannot be the ordinary
	// targetHeader, whose click asks the redirect first — that redirect refuses the view's own head
	// ([Model.openRunAt]) and setExpanded refuses the flag on a framed run (transcript.go), which is
	// exactly right for a row that must not open a second view of the run already on screen (ADR
	// 0063: a run has two shapes, the collapsed row and this view) and exactly wrong for a marker
	// advertising rows to unfold.
	if root.rooted() && !suffix {
		head := t.entries[root.first-1]
		// The header is FOUR rows. The first three are the band: a blank black row, the trail, and
		// another blank black row (breadcrumbBandRows), all three one click surface — the band is the
		// way back up as a whole, so a click that lands a row above or below the words still leaves
		// the view. The fourth is a blank row beneath the band holding the view's content off it
		// exactly as the frame's own gap row holds the transcript off the bottom block. That spacer is
		// unpainted and carries no target — it is a row of nothing, and a click on it belongs to no
		// block — but it is part of the header, so it freezes with the band rather than scrolling
		// away and letting the first block ride against it.
		pad := breadcrumbPadRow(th, width)
		for row := range breadcrumbBandRows {
			ln := pad
			if row == breadcrumbTrailRow {
				ln = breadcrumbRow(th, root.trail(t.entries), width, backHint)
			}
			lines = append(lines, ln)
			targets = append(targets, lineTarget{kind: targetBreadcrumb})
			cells = append(cells, -1)
			pads = append(pads, false)
			padSeps = append(padSeps, -1)
		}
		lines = append(lines, "")
		targets = append(targets, lineTarget{})
		cells = append(cells, -1)
		pads = append(pads, false)
		padSeps = append(padSeps, -1)
		header = userBlock{start: 0, count: len(lines)}
		if strings.TrimSpace(head.tool.task) != "" {
			prompt := paintInput{
				kind:       entryUser,
				text:       head.tool.task,
				entryState: entryState{expanded: head.taskExpanded},
			}
			appendJoined(paintedSegment{kind: segmentPrompt, head: root.first - 1}, false,
				renderEntryLines(th, prompt, width, blink).retargeted(targetTask), nil)
		}
	}

	// A stage view paints no preview at all ([transcript.previewAt]); its rows are its own walk.
	if root.stage.isStage() {
		t.paintStage(th, width, blink, root, func(depth, head int, block blockPaint) {
			appendJoined(paintedSegment{kind: segmentStage, head: head, depth: depth}, false, block, nil)
		})
		t.paints.laid(len(index), len(lines))
		return renderedTranscript{
			lines: lines, userBlocks: userBlocks, targets: targets, header: header, cells: cells,
			pads: pads, padSeps: padSeps, index: index,
		}
	}
	previewAt := t.previewAt(root)
	// The full walk lays the preview the moment it reaches a head at or past previewAt, so one at or
	// before start is laid above block start and is no part of the suffix.
	if suffix && previewAt >= 0 && previewAt <= start {
		previewAt = -1
	}
	// paintPreview appends the in-progress buffer as a block of its own run, at index at
	// ([transcript.previewBlock]), as the index's preview segment.
	paintPreview := func(at int) {
		depth, preview := t.previewBlock(th, width, blink, root)
		appendJoined(paintedSegment{kind: segmentPreview, head: at, depth: depth}, false, preview, nil)
	}

	// records is the walk's one painter-record buffer: a block states its records into it
	// ([transcript.resolveBlock]) only where its paint needs them — a single entry's own record, and
	// a span's records on the miss that draws it — and its key is read off the entries in place
	// ([blockKeyOver]), so an all-hit repaint states no record for an entry a block covers. A block's
	// records live until the next block is resolved, and its paint is drawn (or served) before that.
	var records []paintInput
	// The item runs a retry superseded (retiredAttempts): each is stepped over whole, head and run,
	// because an item keeps ONE row — the one its latest attempt heads.
	retired := retiredAttempts(t.entries)
	for i := start; i < root.last; {
		// The preview is painted the moment the walk reaches its run's end. The test is >= rather
		// than == because the walk SKIPS index ranges — a collapsed run's span, a folded tool run's
		// members — and a preview whose index fell inside one would otherwise never be painted.
		if previewAt >= 0 && i >= previewAt {
			paintPreview(i)
			previewAt = -1
		}
		if retired[i] {
			i += 1 + subAgentSpan(t.entries, i)
			continue
		}
		// The entry the walk stands on, stated once as the record the painters read ([paintInput]):
		// the resolver hands THAT to its painter, and its key names the same terms read off the
		// entries in place ([blockKeyOver]), so what a block paints and what its memo names cannot
		// part company (paintcache.go). The entries themselves stay with the walk and the key, which
		// are the only parts that need them — where a block ENDS is a question about the list
		// (toolBlockAt, subAgentSpan), never about a paint.
		in := root.painted(&t.entries[i])
		// One question, asked once: what block starts here? The answer carries its shape, the records
		// it covers, its paint and the index the walk resumes at ([resolvedBlock]), so the step past a
		// folded run or a collapsed span is stated by the code that resolved that span rather than by
		// a per-branch `i += …` — the one arithmetic in the renderer whose off-by-one would silently
		// skip a block or paint it twice.
		block := t.resolveBlock(i, in, width, blink, root, records)
		// the buffer handed back; the next block overwrites it
		records = block.ins
		key := block.key(th, width, blink, root)
		seg := paintedSegment{kind: segmentBlock, head: i, key: key, depth: in.depth, closes: block.closes}
		// Laid against the paint on screen (relayView), a block whose key base recorded for its head
		// keeps base's rows: it is neither drawn nor looked up. Every other block is laid as a full
		// walk lays it.
		if from := base.match(i); base.holds(from, key) {
			appendHeld(seg, block.isUser, from)
		} else {
			appendJoined(seg, block.isUser, t.paintBlock(i, key, func() blockPaint { return block.draw(th) }), from)
		}
		// A block ending on an OPEN span does not end the run: that span follows, railed one level
		// deeper, and the separator between the two belongs to THAT rail rather than to the block's
		// own depth. Without it the frame would break for one blank row directly under the ┌─┶ that
		// opened it (railJoin reads this as the join's left half).
		if block.openTail {
			prevBlockDepth = in.depth + 1
		}
		i = block.next
	}
	if previewAt >= 0 {
		paintPreview(root.last)
	}
	t.paints.laid(len(index), len(lines))
	return renderedTranscript{
		lines: lines, userBlocks: userBlocks, targets: targets, header: header, cells: cells,
		pads: pads, padSeps: padSeps, index: index,
	}
}

// previewAt is the index the live buffer paints AT — the end of the run that filled it
// (transcript.runEnd), which is where that run's blocks end rather than where the list does. In a
// serial session, and for the human's own conversation, the two are the same index and the preview
// lands exactly where it always did; while siblings run at once it lands inside the child that is
// talking instead of after whichever child was announced last. −1 means the buffer is not painted
// this frame at all: nothing is streaming, or the run holding it is collapsed and its whole span
// elided with it.
//
// A rooted paint asks one question more, and asks it first: whether the run holding the buffer is
// the view's own or one of its descendants (runUnder). A sibling's tokens land at an index the walk
// never reaches, and the parent's at the end of a span the walk stops inside — either would paint
// another agent's live sentence into this run's view.
//
// A stage view paints no preview at all: it lists item rows, each eliding its own run, and the run
// the stage's workflow stands in is not on screen.
func (t *transcript) previewAt(root paintRoot) int {
	if root.stage.isStage() || !t.streaming || !runUnder(t.entries, t.pendingRun, root.ref) ||
		insideCollapsedRun(t.entries, t.pendingRun, root.ref) {
		return -1
	}
	return t.runEnd(t.pendingRun)
}

// previewBlock paints the in-progress buffer as a block of its own run, and the depth it is laid
// at. What it paints is previewTail over the buffer's own tail — the buffer hands out only the lines
// the preview can need (streamBuf.tail), and previewTail then holds the trailing blank lines back
// and keeps its last previewTailLines raw lines, so a repaint costs a viewport rather than a whole
// reply at both seams. Both cuts are display-only: the buffer itself keeps every byte. An empty
// buffer still renders its lone marker line, so the human sees that streaming has begun.
//
// The live buffer is painted at the depth that FILLED it (transcript.pendingRun), like every
// committed block above: its own rail is what says which run is talking, and a delegate that
// streams before producing any entry needs nothing else to announce the level.
//
// It paints as renderEntryLines paints an answer, with one difference: its markdown is drawn through
// the paint cache's segment memo ([paintCache.previewSegments]), so a frame draws only the segments
// the last token moved and serves the rest ([segmentMemo]). blink is the frame's, as every block
// painter takes it; an answer has no star to blink, so its rows do not read it.
func (t *transcript) previewBlock(th theme, width int, _ bool, root paintRoot) (int, blockPaint) {
	depth := t.pendingRun.depth - root.depth
	text := previewTail(t.pending.tail(previewTailLines))
	return depth, renderAnswer(th, text, depth, railedWidth(width, depth), t.paints.previewSegments())
}

// renderAnswer paints an assistant message's text at depth: its markdown body inside the marker
// gutter of the inner width (the width left of the rail gutter), the marker and then the rail
// re-attached. memo serves the body's segments (renderMarkdownBodyThrough): the streaming preview
// passes its own, and a committed reply, served whole from the block rows, passes nil.
func renderAnswer(th theme, text string, depth, inner int, memo *segmentMemo) blockPaint {
	marker := th.glyphs.assistant + " "
	body := renderMarkdownBodyThrough(memo, th, text, inner-th.measure.Width(marker))
	return plainPaint(railLines(th, withMarker(th, marker, body), depth))
}

// renderPreview is the preview's own rows alone — what renderView lays down for the live buffer
// when it is the last block, the separator above it excluded — as a paint of their own, with no
// index of its own (the splice keeps the preview's segment), and false where renderView would paint no preview at all. It
// is the stream-only repaint's half of the paint ([Model.splicedPaint]): a pure append moves
// nothing above those rows (transcript.streamGen), so the rows the last full paint laid above them
// stand and these replace the old preview. The rows go through renderView's own [eachBlockRow], so
// the two lay the same bytes and the same click map; the head index handed it is the preview's own
// (previewAt), where renderView hands the walk's index at or past it — a difference no row spends,
// since an answer's paint marks no click surface (renderEntryLines, plainPaint).
func (t *transcript) renderPreview(th theme, width int, blink bool) (renderedTranscript, bool) {
	if width < 1 {
		width = 1
	}
	root := t.paintRoot()
	at := t.previewAt(root)
	if at < 0 {
		return renderedTranscript{}, false
	}
	_, preview := t.previewBlock(th, width, blink, root)
	n := len(preview.lines)
	out := renderedTranscript{
		lines:   make([]string, 0, n),
		targets: make([]lineTarget, 0, n),
		cells:   make([]int, 0, n),
		pads:    make([]bool, 0, n),
		padSeps: make([]int, 0, n),
	}
	eachBlockRow(at, preview, func(ln string, target lineTarget, cell int, pad bool) {
		out.lines = append(out.lines, ln)
		out.targets = append(out.targets, target)
		out.cells = append(out.cells, cell)
		out.pads = append(out.pads, pad)
		out.padSeps = append(out.padSeps, -1)
	})
	return out, true
}

// reserveWidgetCells holds every rendered line inside limit columns in the measure the VIEWPORT
// WIDGET spends them in, breaking the few that overrun onto rows of their own. limit is the
// viewport's OWN width — the transcript width the paint was composed to plus the right gutter
// (bodyRightGutter) — because that is the width the widget compares its lines against.
//
// It is the painter reserving the widget's extra cells, and it is here because the two measures in
// play disagree about exactly the clusters ADR 0030's Context names. The painter wraps in its own
// measure — ansi.WcWidth until a terminal answers mode 2027 — where a VARIATION SELECTOR-16 glyph
// (⚠️ ✔️ ℹ️) is ONE cell; the transcript body is drawn in the viewport widget's measure — View
// composes it the way bubbles/v2@v2.1.0 viewport.go's View did ([Model.transcriptBody]): it
// measures each visible row with ansi.StringWidth and cuts one over the width with ansi.Cut, both
// hard-wired to ansi.GraphemeWidth, where the same glyph is TWO. With the widget's soft wrap off
// (newModel) a line the painter had filled to the column and that measure counted wider than the
// width had its tail CUT — the trailing glyph the painter drew never reached the screen at all.
// Breaking the line here gives that glyph a row instead, and the row map stays 1:1 because the
// break makes it a stored line rather than a second row of one.
//
// The break MIRRORS the widget (ADR 0030 §6 — a mirror's oracle is the widget, never the painter):
// it asks ansi.StringWidth and cuts with ansi.Cut, the very two calls the viewport's own wrap made,
// so the painter breaks precisely where the body's cut would have fallen and a broken row is styled
// the way that wrap styled it. And it is the LAST thing that happens to the paint, after every block is
// composed: the wrap the painter CHOSE is untouched, so a surface whose own limit is narrower than
// the frame — a table cell, a pop-up body — keeps breaking in the painter's measure exactly as
// ADR 0030 §7 decided, and only a line that would really have lost cells is re-laid. On content the
// two measures agree about (everything without a VS16 or ZWJ cluster) nothing here fires and the
// paint is returned as it came.
//
// Lines, targets, pads, user-block spans and the block-to-row index move TOGETHER. A continuation row carries the target
// and the pad flag of the line it came from (and a half row's stood-in separator rides its first
// row alone, so a break never copies it twice) — every physical row a header occupies is the same click surface
// ([blockPaint.add]) — and a block's span is moved by the rows added above it and stretched by the
// rows added inside it, so the accounting the mouse reads is still the one the paint laid down.
//
// It is paid once per block, not once per repaint: a block stores its lines' widget widths when it
// is painted ([blockPaint.cells]) and, where its paint width names the viewport it is shown in
// ([storedBreakLimit]), breaks its own overrunning lines there by this very rule
// ([blockPaint.brokenAt]). So a repaint served from the cache measures none of the lines it was
// handed and breaks none of them — an overrunning scrollback costs what one with no overrun does —
// and only the unmeasured lines — separators, the breadcrumb, the streaming preview — are measured
// here, each settled by its byte length first. A paint with no cache behind it arrives unbroken
// and is broken here: that cold path is the reference the stored break is held to. The stored
// break matches it only at limit = width + bodyRightGutter, the one viewport a paint composed to
// width is shown in (Model.transcriptWidth); reserved at any other limit, a cached paint is not
// what the cold path gives. What it returns carries no cells: its broken rows were never measured.
//
// A partial paint's handed prompt (stickyPrompt) is held to the same limit by the same rule, so a
// sticky row breaks where the full paint's row of that block does, and the partial mark and its
// estimate of the rows above the tail (unlaidRows) ride along.
func (r renderedTranscript) reserveWidgetCells(limit int) renderedTranscript {
	if limit < 1 {
		return r
	}
	r.stickyPrompt = r.stickyPrompt.reserved(limit)
	// widthOf is line i's width in the widget's measure: the width its block stored when it was
	// painted (renderedTranscript.cells), measured here only for a line no block measured.
	widthOf := func(i int) int {
		if i < len(r.cells) && r.cells[i] >= 0 {
			return r.cells[i]
		}
		return widgetWidth(r.lines[i])
	}
	// first is the first line the body would cut — nothing above it moves — and firstWidth its
	// width, so the line that settles the question is not measured twice. The byte length is asked
	// before any width, as overWidgetWidth asks it.
	first, firstWidth := -1, 0
	for i, ln := range r.lines {
		if len(ln) <= limit {
			continue
		}
		if w := widthOf(i); w > limit {
			first, firstWidth = i, w
			break
		}
	}
	if first < 0 {
		return r
	}

	lines := make([]string, 0, len(r.lines)+1)
	targets := make([]lineTarget, 0, len(r.lines)+1)
	var pads []bool
	if r.pads != nil {
		pads = make([]bool, 0, len(r.lines)+1)
	}
	var padSeps []int
	if r.padSeps != nil {
		padSeps = make([]int, 0, len(r.lines)+1)
	}
	// shift[i] is how many EXTRA rows the lines before i added between them: the offset a line
	// index at i moves by, and — differenced across a span — the rows that span grew by.
	shift := make([]int, len(r.lines)+1)
	for i, ln := range r.lines {
		segs := []string{ln}
		switch {
		case i == first:
			segs = widgetRows(ln, firstWidth, limit)
		case i > first && len(ln) > limit:
			if w := widthOf(i); w > limit {
				segs = widgetRows(ln, w, limit)
			}
		}
		target := lineTarget{}
		if i < len(r.targets) {
			target = r.targets[i]
		}
		pad := i < len(r.pads) && r.pads[i]
		sep := -1
		if i < len(r.padSeps) {
			sep = r.padSeps[i]
		}
		for range segs {
			targets = append(targets, target)
			if pads != nil {
				pads = append(pads, pad)
			}
			if padSeps != nil {
				// one separator was stood in for, so only the line's first row copies as it
				padSeps = append(padSeps, sep)
				sep = -1
			}
		}
		lines = append(lines, segs...)
		shift[i+1] = shift[i] + len(segs) - 1
	}

	// One rule for every span the paint published, the rooted paint's own header included: a span is
	// moved by the rows added above it and stretched by the rows added inside it.
	moved := func(b userBlock) userBlock {
		start := clampInt(b.start, 0, len(r.lines))
		end := clampInt(b.start+b.count, start, len(r.lines))
		return userBlock{start: b.start + shift[start], count: b.count + shift[end] - shift[start]}
	}
	blocks := make([]userBlock, len(r.userBlocks))
	for i, b := range r.userBlocks {
		blocks[i] = moved(b)
	}
	header := r.header
	if header.count > 0 {
		header = moved(header)
	}
	// The index is the same rule twice per segment: its separator and its own rows are spans of
	// their own, so the rows a break adds are counted where they landed and the index still
	// partitions the lines.
	var index []paintedSegment
	if r.index != nil {
		index = make([]paintedSegment, len(r.index))
		for i, seg := range r.index {
			seg.sep, seg.rows = moved(seg.sep), moved(seg.rows)
			index[i] = seg
		}
	}
	return renderedTranscript{
		lines: lines, userBlocks: blocks, targets: targets, header: header, pads: pads,
		padSeps: padSeps, index: index, partial: r.partial, stickyPrompt: r.stickyPrompt,
		unlaidRows: r.unlaidRows,
	}
}

// widgetWidth is ln's width in the measure the viewport WIDGET reads its lines in —
// ansi.StringWidth, the call bubbles' viewport makes (ADR 0030 §6: a mirror's oracle is the widget)
// — and the one place the reserve and the paint that stores widths for it ([measuredCells]) measure
// through. It counts its calls (widgetMeasures) and does nothing else.
func widgetWidth(ln string) int {
	widgetMeasures.Add(1)
	return ansi.StringWidth(ln)
}

// widgetMeasures counts widgetWidth calls, process-wide. It exists for the tests that pin how many
// lines a repaint measures (paintcache_test.go) and is read by nothing else; it is atomic because
// the transcript renders from parallel tests, and those tests read it only when running alone.
var widgetMeasures atomic.Int64

// measuredCells is the widget width of every line of a freshly painted block that could be wider
// than the width it was painted to, and -1 for the rest ([blockPaint.cells]). The BYTE length is
// asked first and settles most lines for nothing: a display cell costs at least one byte, so a line
// no longer than width in bytes cannot be wider than width in cells — nor than the viewport, which
// is never narrower than the paint (transcriptWidth) — and reserveWidgetCells settles such a line
// by its byte length again should it ever be asked about a narrower limit.
func measuredCells(lines []string, width int) []int {
	cells := make([]int, len(lines))
	for i, ln := range lines {
		cells[i] = -1
		if len(ln) > width {
			cells[i] = widgetWidth(ln)
		}
	}
	return cells
}

// dropBlankTail drops the rows a break opened for cells that show NOTHING — the trailing pad of a
// squared line (squareLine, boxdraw.go), counted in the painter's measure and therefore counted
// higher by the widget. Spending a row of the transcript on a run of spaces would put a blank line
// through the middle of a block where the body's cut simply ended the row, and the reserve is
// here to keep GLYPHS on the screen, not padding.
func dropBlankTail(segs []string) []string {
	for len(segs) > 1 && strings.TrimSpace(ansi.Strip(segs[len(segs)-1])) == "" {
		segs = segs[:len(segs)-1]
	}
	return segs
}

// widgetRows is the reserve's per-line rule: ln, whose widget width is width, broken into the
// limit-column rows the viewport widget would have drawn it on, less a tail of rows that show
// nothing. The reserve ([renderedTranscript.reserveWidgetCells]) and the break a block's paint
// takes when it is stored ([blockPaint.brokenAt]) both break through it, so the two cannot part.
func widgetRows(ln string, width, limit int) []string {
	return dropBlankTail(splitAtWidgetWidth(ln, width, limit))
}

// storedBreakLimit is the viewport width a paint composed to width is shown in — width plus the
// right gutter, the inverse of Model.transcriptWidth — or 0 where the paint width cannot say: at
// transcriptWidth's floor of one column the viewport may be one column wide or two. A paint stored
// at a width with a limit is broken there ([blockPaint.brokenAt]); one at the floor is stored whole
// and the reserve breaks it at whichever limit it is handed, exactly as on the cold path.
func storedBreakLimit(width int) int {
	if width <= 1 {
		return 0
	}
	return width + bodyRightGutter
}

// brokenAt is the paint with every line its cells count wider than limit broken onto rows of its
// own by the reserve's rule ([widgetRows]) — the break [renderedTranscript.reserveWidgetCells]
// would make for it at limit, made once, when the paint is stored ([transcript.paintBlock]). Each
// row carries its line's mark whole, the pad flag included, as the reserve's rows carry its target
// and pad flag, and a width no greater than limit — the columns the cut gave it, never measured
// again — so a repaint reserved at limit finds nothing to break and nothing to measure. A paint
// with no cells, or none over limit, is returned as it came.
func (p blockPaint) brokenAt(limit int) blockPaint {
	first := slices.IndexFunc(p.cells, func(c int) bool { return c > limit })
	if first < 0 {
		return p
	}
	lines := append(make([]string, 0, len(p.lines)+1), p.lines[:first]...)
	targets := make([]lineMark, first, len(p.lines)+1)
	copy(targets, p.targets) // a mark past the painter's own is the zero mark appendJoined reads
	cells := append(make([]int, 0, len(p.lines)+1), p.cells[:first]...)
	for i := first; i < len(p.lines); i++ {
		mark := lineMark{}
		if i < len(p.targets) {
			mark = p.targets[i]
		}
		width := p.cells[i]
		if width <= limit {
			lines, targets, cells = append(lines, p.lines[i]), append(targets, mark), append(cells, width)
			continue
		}
		for k, row := range widgetRows(p.lines[i], width, limit) {
			lines, targets = append(lines, row), append(targets, mark)
			cells = append(cells, min(limit, width-k*limit))
		}
	}
	return blockPaint{lines: lines, targets: targets, cells: cells}
}

// splitAtWidgetWidth cuts ln into limit-column runs in the widget's measure — the viewport's own
// soft wrap (bubbles/v2@v2.1.0 viewport.go:415-440), which is what makes the rows this returns the
// rows that widget used to draw for the same line. ansi.Cut carries the styling of the run it
// slices through onto each piece, so a broken row is coloured like the line it came from. width is
// ln's own widget width (widgetWidth), which the caller has already had to know to decide the cut.
func splitAtWidgetWidth(ln string, width, limit int) []string {
	out := make([]string, 0, width/limit+1)
	for idx := 0; idx < width; idx += limit {
		out = append(out, ansi.Cut(ln, idx, idx+limit))
	}
	return out
}

// paintRoot is the window of the transcript ONE paint covers: the entry range the walk may lay
// down, the depth every row inside it is rebased by, and the run that answers for both. The zero
// value — no run, the whole list, no rebase — is the ordinary whole-transcript paint, which is what
// keeps a session that never opens a run view painting exactly what it always did, byte for byte.
//
// It is resolved ONCE per render ([transcript.paintRoot]) and handed down from there, because its
// two halves are two readings of one entry: a paint that re-derived the head at each question could
// bound the walk by one run and rebase its rows by another.
//
// Rebasing is the whole of what makes a view a view. Nothing is rewritten and no entry moves: the
// records the painters read are handed their depth less the root's, so a child's blocks paint as
// top-level rows — no rail, wrapped to the full column — while the entries themselves still say
// exactly where they sit in the conversation.
//
// A STAGE view is rooted the same way at a workflow block ([transcript.setStage]): the block is the
// head the header is read off, its span is the window, and its own depth — the depth its item heads
// stand at — is the rebase, so an item row paints as a top-level delegation row. What the walk lays
// down there is the stage's item rows alone ([stageRows]), never the span's whole run.
type paintRoot struct {
	ref   runRef     // the run the paint is rooted at, as the paint key names it (paintcache.go)
	stage stageLevel // the workflow stage a stage view lists, and the zero value on any other paint
	first int        // the first entry the walk may paint: the root's head is NOT painted, being the header
	last  int        // one past the last — the end of the root's span, or of the entry list
	depth int        // the root run's own nesting level: what every painted row's depth is rebased by
}

// rooted reports whether this paint covers ONE run or one workflow stage rather than the whole
// transcript.
func (r paintRoot) rooted() bool { return !r.ref.isTop() || r.stage.isStage() }

// painted states one entry as its painter's record ([entry.painted]), rebased to the root.
func (r paintRoot) painted(e *entry) paintInput {
	in := e.painted()
	in.depth -= r.depth
	return in
}

// appendInputs states a whole block's entries as painter records ([entry.painted]), in the order
// the block covers them, rebased to the root and appended to dst. A multi-entry block calls it on
// the miss that draws it alone ([resolvedBlock.draw]): its key is read off the same entries in place
// ([blockKeyOver], which names exactly [blockKey]'s key over these records), so a hit states no
// ≈ 832 B record per covered entry — a collapsed run's whole span included. The draw hands it the
// walk's one record buffer cut back to empty ([transcript.renderView]), so a repaint's misses state
// their records into the same backing array rather than a fresh one per block.
func (r paintRoot) appendInputs(dst []paintInput, entries []entry) []paintInput {
	at := len(dst)
	for i := range entries {
		dst = append(dst, entries[i].painted())
	}
	r.rebase(dst[at:])
	return dst
}

// rebase rewrites a block's painter records to the root's level, in place — the records are stated
// afresh for the block being resolved ([paintRoot.appendInputs]), never shared with the entries
// they were read off. It is the one place the rebase reaches a multi-entry block, so a block's head
// and its span can never be painted at levels that disagree, and it is what the paint key reads:
// the records the rows are drawn from are the records the key names (paintcache.go).
func (r paintRoot) rebase(ins []paintInput) []paintInput {
	for i := range ins {
		ins[i].depth -= r.depth
	}
	return ins
}

// paintRoot resolves the window this paint covers from the run the transcript is rooted at
// ([transcript.setRoot]): the head that run hangs off, the span behind it, and the level that span
// stands at.
//
// A root whose head the list no longer holds — a run whose entries a /clear or a session switch took
// away — resolves to the WHOLE transcript rather than to an empty view: the Model pops such a view
// the moment it notices, and a frame painted before that lands shows the conversation instead of a
// blank screen.
//
// A stage root resolves to its workflow block's span, rebased by the block's own depth; one whose
// block is gone resolves to the whole transcript by the same rule.
func (t *transcript) paintRoot() paintRoot {
	whole := paintRoot{last: len(t.entries)}
	if t.stage.isStage() {
		at, ok := stageBlockAt(t.entries, t.root, t.stage)
		if !ok {
			return whole
		}
		return paintRoot{
			ref:   t.root,
			stage: t.stage,
			first: at + 1,
			last:  at + 1 + subAgentSpan(t.entries, at),
			depth: t.entries[at].depth,
		}
	}
	if t.root.isTop() {
		return whole
	}
	at, ok := runHeadAt(t.entries, t.root)
	if !ok {
		return whole
	}
	return paintRoot{
		ref:   t.root,
		first: at + 1,
		last:  at + 1 + subAgentSpan(t.entries, at),
		// The HEAD answers for the run's depth, not the ref the caller handed in: the two agree by
		// construction — a run's entries stand one level below the call that opened them
		// (transcript.closeRun builds its ref from exactly this) — and the head is the half this
		// paint has in front of it.
		depth: t.entries[at].depth + 1,
	}
}

// trail is the breadcrumb's text for this paint: the trail of the run it is rooted at
// ([breadcrumbTrail]), or — for a stage view — of the run the stage's workflow stands in, then the
// workflow and the stage ([stageTrail]).
func (r paintRoot) trail(entries []entry) string {
	if r.stage.isStage() {
		return stageTrail(entries, r.first-1, r.stage.index())
	}
	return breadcrumbTrail(entries, r.ref)
}

// paintStage lays a stage view's rows down through the walk's own join (renderView's appendJoined):
// a `round N` sub-header where the stage has run more than one round, and each item's row — its
// latest attempt's head, resolved and keyed exactly as the walk resolves a delegation row, so the row
// and its receipt summary read as they do anywhere else — with its earlier attempts as dim
// `attempt N` sub-rows beneath it, each marked as that attempt's own run head (targetHeader), so a
// click or ⏎ opens it ([Model.openRunAt]).
func (t *transcript) paintStage(th theme, width int, blink bool, root paintRoot,
	appendJoined func(depth, head int, block blockPaint)) {
	at := root.first - 1
	name := t.entries[at].workflow.stages[root.stage.index()].name
	var records []paintInput
	for _, row := range stageRows(t.entries, at, name) {
		if row.head < 0 {
			header := hangingWrap(th, th.toolLabel, "", workflowRoundWord+strconv.Itoa(row.round), width)
			appendJoined(0, at, plainPaint(header))
			continue
		}
		in := root.painted(&t.entries[row.head])
		block := t.resolveBlock(row.head, in, width, blink, root, records)
		records = block.ins
		key := block.key(th, width, blink, root)
		var paint blockPaint
		// Joined into a fresh paint: the row may be the cache's own stored slices.
		paint.join(t.paintBlock(row.head, key, func() blockPaint { return block.draw(th) }))
		for _, attempt := range row.attempts {
			label := stageAttemptWord + strconv.Itoa(t.entries[attempt].item.attempt)
			paint.addFor(attempt-row.head, hangingWrap(th, th.toolLeader, workflowBodyIndent+workflowBodyIndent, label, width), targetHeader)
		}
		appendJoined(in.depth, row.head, paint)
	}
}

// stageAttemptWord leads an earlier attempt's sub-row in a stage view: `attempt N`.
const stageAttemptWord = "attempt "

// resolvedBlock is the answer to "what block starts at this entry?": everything
// [transcript.renderView] needs to lay one block down and step past it, resolved together — the
// shape that draws it, the records that shape covers, the paint itself, and where the walk resumes.
//
// The last of those is why the record exists. The advancement used to be hand-written inside each
// branch of the shape chain (`i += span`, `i += calls-1`, `i = grp[end].at`), which made the walk's
// one silent failure — skipping a block, or painting it twice — something five separate lines could
// cause. Here the span a shape resolved and the step past it are stated in the same breath, by the
// code that resolved the span.
type resolvedBlock struct {
	shape blockShape // which painter draws it, as the paint key names the branch (paintcache.go)
	// covers is the entries the block covers, its head first: what the key is read off in place
	// ([resolvedBlock.key]) and what draw states as the painter's records on a miss. It is the
	// shared entries array itself, and nothing here writes through it.
	covers []entry
	// ins is the walk's record buffer handed back for the next block: a single entry's own record,
	// or — for a block covering a span — the buffer cut back to empty, which its draw states the
	// span's records into on a miss.
	ins []paintInput
	// live is whether the block still holds an open call — each shape's own rule (blockState.live).
	live bool
	// fold is a Tools umbrella's large/folded answer, the zero value for every other shape
	// (paintKey.large/folded).
	fold umbrellaFold
	// draw is the paint, called only when the cache misses (transcript.paintBlock). The theme is
	// its ARGUMENT rather than something it closes over: a closure holding the ≈ 32 KB theme moved
	// it to the heap on every block resolved, hit or miss, so the repaint of an all-hit scrollback
	// cost a theme copy per block. It states its records into the walk's record buffer, and so is
	// valid only until the walk resolves the next block into the same buffer
	// ([transcript.renderView]).
	draw func(th theme) blockPaint

	next   int  // where the walk resumes: past the block's own entries, and past a collapsed span's elided ones
	isUser bool // the block is a user prompt, and so a sticky-header section (userBlock)
	closes bool // the seam ABOVE this block closes a delegation's span with a ┊ (appendJoined, railJoin)
	// openTail says the block ends on an OPEN span the walk is about to step INTO: that span is
	// railed one level deeper than the block's own depth, so the seam below joins from there rather
	// than from the depth this block stood at.
	openTail bool
}

// key is the block's paint key, read off the entries it covers in place ([blockKeyOver]): the key
// [blockKey] names over the records its draw would state, without stating them.
func (b *resolvedBlock) key(th theme, width int, blink bool, root paintRoot) paintKey {
	return blockKeyOver(b.shape, b.covers, th, width, blink, b.live, root, b.fold)
}

// resolveBlock answers what block starts at entry index head, whose painter record is in. It is the
// renderer's ONE block-shape decision, and the only place a shape's span is turned into a step: the
// folded tool-block shapes are the shape answer's ([toolBlockAt]), asked once at the walk's index and
// in the one order that answer states, and an entry in none of them is a run's framed head or a block
// of its own.
//
// It reads the entry LIST, because where a block ends is a question about the list (toolBlockAt,
// subAgentSpan); everything it hands back speaks in paint records
// instead, which is what keeps a painter to what it needs to draw and nothing it could write through
// (paintcache.go, ADR 0011).
//
// buf is the walk's one record buffer, handed back as [resolvedBlock.ins] for the walk to pass in
// again for the next block. A single entry's record is appended to buf[:0] here; a block covering a
// span states its records into buf[:0] inside draw, which only a miss calls, and keys off the
// entries in place ([resolvedBlock.covers]) — so a hit copies no entry it covers. Nothing a hit
// needs is built here beyond the key's own inputs — the painter's (the records, a group's member
// rows) are built inside draw.
func (t *transcript) resolveBlock(head int, in paintInput, width int, blink bool,
	root paintRoot, buf []paintInput) resolvedBlock {
	// A descent used to be announced by a label block of its own, and then by the delegation's own
	// header row opening a ┌─┶ frame over its span. Neither happens now: under ADR 0063 a
	// delegation has the collapsed row it wears in this list and its run view, and no third shape
	// (docs/layout/tool-layout.md, "Grouped Sub-agents").
	//
	// The tool-block shape is asked ONCE, at the walk's own index, of the one answer the fold side
	// asks too (toolBlockAt), so paint and fold cannot come to disagree about which block an entry
	// is in. The walk's index can be a group member and not its head — a list resuming after an open
	// member — so the head and member position are read off the answer, never assumed from head.
	b := toolBlockAt(t.entries, head)
	switch b.kind {
	case shapeSubAgentGroup, shapeSkillGroup:
		// Adjacent delegations fold into ONE "✦ Sub-agents (N)" list, asked first (toolBlockAt)
		// because every member of one is also a run head and would otherwise resolve as a block of
		// its own below. The question is asked at every member and not only at the first: a member
		// carrying the open flag ENDS this block, so the list resumes in a second block of the same
		// shape after it, headerless, its rows still counted against the whole group.
		//
		// Only an UNFRAMED member can carry that flag: setExpanded refuses it on any head with a run
		// to open (transcript.go), so the block that stops at one steps past a member with no span
		// rather than into a railed one, and a framed member's span is skipped whole, by the rule
		// below.
		//
		// Adjacent SKILL FETCHES fold the same way, under one "✦ Skill (N)" (the issue register,
		// "load_skill renders as a raw tool"): a fetch is the run taking instructions on, and two of
		// them in a row are one act with two rows, not two cards. It is one mechanism with two
		// participants — the same derivation asked of another tool name and the same painter — so
		// nothing here restates what a group is. The shape answer asks it after the delegation list,
		// which a delegation head answers and this rule must never see, and BEFORE the umbrella,
		// because the presenter marks a fetch solo (presentToolCall): a mixed "✦ Tools" would bury
		// the instructions the run just took on among the reads around them. A member row opens
		// INLINE and never a run view — opensRun and headsRun stay keyed on sub_agent, so a fetch
		// heads no run to open and the ordinary member painter is what its expanded row falls to
		// (renderSubAgentGroup).
		return t.resolveGroup(head, in, width, blink, root, buf, b)
	case shapeToolSuper:
		// Every groupable call folds under an umbrella — a lone call as a group of one, a single
		// same-label run and adjacent runs of DIFFERENT tools alike, because a run is a ROW of the
		// umbrella rather than a block of its own, so only a call that groups with nothing (a solo or
		// targetless one) falls through to the single block below. The walk's index is the
		// umbrella's head by construction — every shape either advances by a single entry or steps
		// over a whole block — and the block is stated from the answer's own head and end all the
		// same.
		//
		// The umbrella covers its calls and nothing else (superGroup.calls), so the walk steps
		// over exactly them. Its per-entry state is in the paint key already: blockKey spans the
		// whole umbrella and spanFlags packs both levels — a member's expanded at bit 0 and a run
		// head's typeExpanded at bit 2 — so opening either level is a different key and a fresh
		// paint (paintcache.go). Its FOLD is the one resolution blockFoldBy states: under
		// auto-collapse a settled and untouched one is folded first; otherwise its size decides — a
		// large umbrella, more type rows than the threshold (umbrellaIsLarge), folds to its header
		// line under the one shared preference (toolsOpen), a small one on its head entry's own flag
		// — and the resolved answer rides the block into the key (paintKey.large/folded), so a
		// settle (a later entry, the Turn's end, a child's report), a threshold edit, a preference
		// flip or the head flag's move is a fresh paint too. Whether it is a group of one is the
		// answer's too (groupOfOne), which the painter draws the call's own block under the header
		// from.
		sup := b.sup
		covers := t.entries[b.head:b.end]
		live := anyOpenEntry(covers)
		fold := umbrellaFold{large: t.umbrellaIsLargeOf(b), folded: t.blockFoldedOf(b)}
		groupOfOne := b.groupOfOne()
		// The head record's level, read here so draw closes over an int and not the record.
		depth := in.depth
		return resolvedBlock{
			shape:  shapeToolSuper,
			covers: covers,
			ins:    buf[:0],
			live:   live,
			fold:   fold,
			draw: func(th theme) blockPaint {
				ins := root.appendInputs(buf[:0], covers)
				return renderSuperGroup(th, superRunViews(ins, sup), railedWidth(width, depth),
					blockState{live: live, blink: blink}, fold, groupOfOne).railed(th, depth)
			},
			next: b.end,
		}
	}
	// A sub-agent run is ONE block, always (layout.md, ADR 0063): its head paints with the
	// cascading summary and the whole span is then skipped outright, which is what elides the
	// inner blocks and every rail and spacer among them — nothing is painted and afterwards
	// taken back. There is no second shape to walk into here. Expanding a delegation opens its
	// RUN VIEW (runview.go), and a view paints the span as a transcript rooted at it, through
	// this same walk with its own bounds — so an inner block keeps its own state there as it
	// always did, and a nested run collapses inside its parent's view by this very rule, at
	// every depth.
	//
	// The paint covers the head AND its span: the collapsed summary counts the work behind
	// the header (subAgentSummary) and the star asks the span whether anything is still open,
	// so a nested entry arriving or landing its result is a different block (paintcache.go).
	//
	// A delegation never reaches this branch: every one is a member of a Sub-agent group, a lone
	// one of a group of one (ownGroup), and the group case above paints it. What reaches it is a
	// Workflow item's run head (entryWorkflowItem), which heads a run but never groups. A run
	// reaching this branch closes with no ┊ at all: the closer belongs to a list resuming after one
	// of its members, and a head standing here stands alone.
	//
	// A block heading a Workflow's item runs (a workflow block, a fan_out card) has a span too
	// (subAgentSpan), but framing is a run head's alone (subAgentFramed), so it never reaches this
	// branch. A fan_out card paints as the block it is, and the walk goes on to the item runs' heads
	// behind it — each a run head (entryWorkflowItem) that reaches this branch and elides its own
	// run; a collapsed card folds its own body and nothing it heads. A workflow block that draws its
	// stage rows — a live one, or one replayed with its structure — is the exception below: its stage
	// rows stand for its item runs, so it steps over its span whole.
	if span := subAgentSpan(t.entries, head); subAgentFramed(in, span) {
		covers := t.entries[head : head+span+1]
		return resolvedBlock{
			shape:  shapeSubAgentRun,
			covers: covers,
			ins:    buf[:0],
			live:   !subAgentReported(in) || anyOpenEntry(covers[1:]),
			draw: func(th theme) blockPaint {
				ins := root.appendInputs(buf[:0], covers)
				return renderSubAgentRun(th, ins[0], ins[1:], width, blink)
			},
			next: head + span + 1, // the span is elided whole: it is read in the run's own view
		}
	}
	// One entry, one block. Which kinds can still be waiting, and which head a prompt stop, are the
	// kind's own answers (entrykind.go); everything else keys as settled and marks no stop.
	//
	// A workflow block carrying a view — its live one, or one replayed from a record that kept it —
	// paints one row per stage (renderWorkflowStages), and those rows are where its item runs are
	// entered — so the item heads behind it, and their runs, are stepped over with it. A block with
	// no view (one replayed from an older record) paints its text, and the walk goes on to the item
	// rows its span holds, which are then the only way in.
	//
	// A workflow block's liveness is its view's rather than an entry flag's: it waits while its
	// Workflow has not ended (workflowView.running), an ask it is waiting on included.
	next := head + 1
	if in.kind == entryWorkflow && in.workflowView.drawsStages() {
		next += subAgentSpan(t.entries, head)
	}
	live := in.kind.hasLiveStar() && !in.done || in.kind == entryWorkflow && in.workflowView.running()
	ins := append(buf[:0], in)
	return resolvedBlock{
		shape:  shapeEntry,
		covers: t.entries[head : head+1],
		ins:    ins,
		live:   live,
		draw: func(th theme) blockPaint {
			return renderEntryLines(th, ins[0], width, blink)
		},
		next: next,
		// A prompt stop, but only the human's OWN: a message addressed to a running sub-agent is
		// an entryUser too (transcript.addUserAt), and it is the depth that parts the two. The
		// prompt the on-screen work belongs to is the top-level one whatever a delegate is being
		// told, so a delegated user block is drawn like a prompt and walked past like a delegate's
		// entry — ctrl+↑/↓ offer stops the reader actually started a turn at.
		isUser: in.kind.isUserPrompt() && in.depth == 0,
	}
}

// renderLines is the line slice alone — the viewport content and the substring-test surface — at
// the star's SETTLED phase: the blink is a fact about the frame being drawn, and a caller that has
// no frame (a width probe, a substring assertion) has no phase either.
func (t *transcript) renderLines(th theme, width int) []string {
	return t.renderView(th, width, false, breadcrumbHint).lines
}

// previewTailLines is how much of the in-flight buffer the streaming preview renders: its last 256
// raw (newline-delimited) lines, never the whole of it. The live buffer is the one block the
// cache's block rows cannot serve — they are keyed by entry index (paintcache.go) and the buffer is
// not an entry — so its block is laid again on EVERY repaint, and repaints fire per 30 ms sink flush
// (sink.go) and at 2 Hz while a tool call is open (model.go, spinner.go). Rendering the whole buffer
// each time was therefore O(len(pending)) per repaint and O(N²) over a streaming turn: measured 95%
// CPU and a 0.48 s click round-trip after 180 s of streaming, against a flat 0.05–0.07 s once the
// same reply is committed and served from the cache. The preview contributes at most one viewport
// of rows at the bottom of the frame, so everything above the tail was being wrapped, styled and
// then thrown away. Within the tail, the cache's segment memo ([segmentMemo]) then draws only the
// markdown segments a token moved; this bound is what keeps the segmenting and the memo's keys a
// viewport's cost.
//
// 256 is a bound, not a measurement — the render seam is handed a width and no height — and it is
// deliberately at least double any realistic terminal: every raw line renders to one or more screen
// rows, so 256 raw lines can never underfill a 256-row window, and the markdown constructs that
// JOIN source lines (a wrapped paragraph) are covered by the same doubling.
const previewTailLines = 256

// previewTail is the text the streaming preview paints for the in-flight buffer's tail s: its
// trailing blank lines held back, and then only its last previewTailLines raw lines. s is already a
// tail — [streamBuf.tail] hands it the last previewTailLines+1 lines rather than the whole reply,
// so the scan below costs a viewport, which is what this bound has always promised. The trim is
// trimTrailingBlankLines' rule and holds for its reason — a mid-stream "\n\n" may be a paragraph
// break the model is about to continue, so the buffer keeps it while the preview must not grow a
// wobbling gap above the footer. Both cuts are display-only; s itself is never touched.
//
// It scans backwards for the newlines it needs instead of splitting s, because a split is itself
// O(len(s)) in allocations on every repaint — part of the very cost this bound exists to remove.
//
// Accepted trade: a markdown construct opened ABOVE the cut (an unclosed code fence, a list) can
// render unstyled in the tail. The preview is transient and mid-stream markdown is best-effort
// already; the committed entry re-renders the full text through the cache and heals it, so no
// fence scanning or state carry-over is warranted here.
func previewTail(s string) string {
	end := len(s) // one past the last byte the preview shows
	for {
		start := strings.LastIndexByte(s[:end], '\n') + 1
		if !blankLine(s[start:end]) {
			break
		}
		if start == 0 {
			return "" // the whole buffer is blank lines
		}
		end = start - 1 // drop the blank line and the newline that opened it
	}
	cut := end
	for range previewTailLines {
		nl := strings.LastIndexByte(s[:cut], '\n')
		if nl < 0 {
			return s[:end] // fewer raw lines than the bound: the trimmed buffer whole
		}
		cut = nl
	}
	return s[cut+1 : end]
}

// resolveGroup turns one folded list of same-tool calls into the block that paints it — the shape
// both the Sub-agent and the Skill group of the shape answer ([toolBlockAt]) resolve through, so a
// fan-out of delegations and a run of skill fetches are laid out by ONE rule and can never come to
// disagree about where a group's block ends. head is the walk's index, where this block starts: the
// group's first member, or a member further in (b.pos > 0) when the list resumes after an open one.
// b.kind names which group this is, for the paint key alone (paintcache.go): what is
// drawn is settled by the members themselves, and [renderSubAgentGroup] reads each row exactly as
// the lone block it folded from. buf is the walk's record buffer, as [transcript.resolveBlock]
// states.
//
// The group's header is a fold ([transcript.blockFoldBy]: settled and untouched under
// auto-collapse first, else on the first member's own flag): FOLDED,
// the group is ONE block covering every member and its span — no open member ends it, since none
// paints a row — and paints its header line alone; the fold rides the block into the paint key
// (resolvedBlock.fold), so the click that folds or opens it is a fresh paint.
func (t *transcript) resolveGroup(head int, in paintInput, width int, blink bool,
	root paintRoot, buf []paintInput, b toolBlock) resolvedBlock {
	grp, pos := b.group, b.pos
	// Only the group's first block carries the header, and so only it can stand folded: a member
	// further in is no block's head (toolBlockAt), so it answers open. The fold is asked of the
	// shape answer resolveBlock already holds, never re-derived from head.
	folded := pos == 0 && t.blockFoldedOf(b)
	end := len(grp) - 1
	for k := pos; k < len(grp) && !folded; k++ {
		if t.entries[grp[k].at].expanded {
			end = k
			break
		}
	}
	// The key covers this block's members and everything still ahead of them in the group:
	// the header's star asks the whole list whether any delegate is still working, and a
	// member's row changes shape the moment its delegation grows a span to reveal, so a key
	// stopping at the last row it paints would serve a stale one (paintcache.go).
	cover := b.end - head
	// The covered entries, read in place by the key and stated as one record each by the draw
	// alone: a member's own record sits at its offset from the head and its span is the records
	// behind it, so what the paint reads is exactly what the key named (paintcache.go).
	covers := t.entries[head : head+cover]
	// count opens the header, and only the group's FIRST block carries one.
	count := 0
	if pos == 0 {
		count = len(grp)
	}
	live := anyOpenEntry(covers)
	// The head record's level, read here so draw closes over an int and not the record.
	depth := in.depth
	// The walk resumes ON the member the block stopped at when that member is open — its span
	// follows as blocks of its own — and past that member's whole span when it is collapsed,
	// which is what elides it.
	open := !folded && t.entries[grp[end].at].expanded
	next := grp[end].at + 1
	if !open {
		next += grp[end].span
	}
	return resolvedBlock{
		shape:  b.kind,
		covers: covers,
		ins:    buf[:0],
		live:   live,
		fold:   umbrellaFold{folded: folded},
		// The records and the member rows are the painter's input alone, so they are built on the
		// miss that paints them: a hit reads only the key, which the covered entries already name.
		draw: func(th theme) blockPaint {
			ins := root.appendInputs(buf[:0], covers)
			members := make([]subAgentMember, 0, end-pos+1)
			for k := pos; k <= end; k++ {
				at := grp[k].at - head
				members = append(members, subAgentMember{
					head:   ins[at],
					span:   ins[at+1 : at+1+grp[k].span],
					offset: at,
					last:   k == len(grp)-1,
				})
			}
			return renderSubAgentGroup(th, count, members, railedWidth(width, depth),
				blockState{live: live, blink: blink}, folded).railed(th, depth)
		},
		next: next,
		// pos > 0 is this block RESUMING a list an open member ended — precisely the spec's
		// "another grouped sub-agent follows the expanded one", and so the one seam in the whole
		// transcript that closes with a ┊. No DELEGATION draws it since ADR 0063: the only member
		// that can be open is unframed, it rails no span, and railJoin's closer arm needs the
		// deeper preceding depth a span would have left behind. A skill fetch has the occasion
		// back — it expands in place, over a body the rail runs down — and the seam it draws is
		// the one the spec wrote (docs/layout/tool-layout.md, Grouped Sub-agents).
		closes:   pos > 0,
		openTail: open,
	}
}

// renderEntryLines renders one committed entry — stated as the record of what a painter may read of
// it ([paintInput]) — into its physical lines, framed for its sub-agent depth, plus what each of
// those lines is to a click. The user prompt is a full-width block; everything else hangs off a
// marker. A Depth > 0 entry is wrapped to the narrower column left of its rail gutter, then each
// line is prefixed by the rail (P3.14) so the nested block reads as a framed sub-section.
//
// Four kinds carry a click surface, for the one reason: they have two states to toggle between. A
// tool call, a scheduled Firing and a stray result share ONE block painter and so one click
// surface: every row of a block that hides something, with the remainder marker keeping its
// open-only meaning and, inside a folded run, each member's rows marked for that member. A prompt
// tall enough to collapse marks every row it paints too, and always has — the whole block is the
// toggle in both shapes (layout.md, "Collapsed and expanded blocks"). Every other kind comes back as plainPaint: a note or an answer paints one way
// whatever is asked of it, and a click there keeps its selection meaning. blink narrows further
// still — a tool call is the only entry that can still be WAITING for something, so it is the only
// header with a star to blink (layout.md, "The live star").
func renderEntryLines(th theme, in paintInput, width int, blink bool) blockPaint {
	inner := railedWidth(width, in.depth)
	switch in.kind {
	case entryUser:
		return renderUserBlock(th, th.glyphs.user+" ", in, inner).railed(th, in.depth)
	case entryInterjected:
		// The human's mid-Exchange remark: the same block the prompt gets — it is the same voice —
		// under the ⧖ marker that says it arrived while the model was already working (ADR 0025).
		// Its skill tokens light up the sent block's way, for the same reason: a skill rides an
		// interjection (ADR 0027), and the record of what the model was given must not depend on
		// whether the remark was delivered mid-run or flushed into a new Exchange.
		return renderUserBlock(th, th.glyphs.interject+" ", in, inner).railed(th, in.depth)
	case entryAssistant:
		return renderAnswer(th, in.text, in.depth, inner, nil)
	case entryToolCall:
		// A delegation that is OVER with nothing behind it reaches this branch as the ordinary tool
		// block it is, and the prompt it carried has nowhere else to go: expanded, it opens the
		// block's body (unframedSubAgentView). The span the question turns on is 0 by construction
		// here — resolveBlock frames every delegation that has one and steps into it, so none ever
		// reaches this case — which is what lets the predicate still be asked through
		// [subAgentFramed] rather than reworded into a second rule about what a run is.
		view := in.tool
		if in.headsRun() && in.expanded && !subAgentFramed(in, 0) {
			view = unframedSubAgentView(in)
		}
		return renderToolBlock(th, view, inner, blockState{
			expanded: in.expanded,
			live:     !in.done,
			blink:    blink,
		}).railed(th, in.depth)
	case entrySchedule:
		// A Firing wears the tool block's shape under the /sessions tag's ⟳ (layout.md, "The firing
		// block"), so one Firing reads the same in the chat and in the browser. live and blink stay
		// false BY CONSTRUCTION rather than by accident: the spinner belongs to the worker driving
		// this session's Exchange and the session is idle while a Firing runs, so an animated header
		// here would claim work is happening in this session. What says the run is going is the
		// block's own static summary (schedule.go, scheduleRunningSummary).
		return renderToolBlock(th, in.tool, inner, blockState{
			expanded: in.expanded,
			glyph:    th.glyphs.scheduleTag,
		}).railed(th, in.depth)
	case entryToolResult:
		return renderOrphanResult(th, in.text, inner, in.expanded).railed(th, in.depth)
	case entryError:
		return plainPaint(railLines(th, hangingWrap(th, th.errorText, th.glyphs.assistant+" ", in.text, inner), in.depth))
	case entryNote, entryCompacted:
		// A fold's trace paints as the note it reads as; its kind is for the record, not the eye.
		return plainPaint(railLines(th, hangingWrap(th, th.noteText, "· ", in.text, inner), in.depth))
	case entryPresented:
		return plainPaint(railLines(th, renderPresentedBlock(th, in.presented, inner), in.depth))
	case entryStartup:
		return plainPaint(railLines(th, renderStartupBox(th, in.startup, inner), in.depth))
	case entrySessionLog:
		return renderSessionLog(th, in.notes, inner, in.expanded).railed(th, in.depth)
	case entryWorkflow:
		return renderWorkflowBlock(th, in.workflowView, in.text, inner,
			blockState{live: in.workflowView.running(), blink: blink}).railed(th, in.depth)
	case entryWorkflowItem:
		// A Workflow item's head with no run behind it yet — its child has not recorded a thing — is
		// still the delegation row it will be, never a tool block: it has no call to show.
		return renderSubAgentRun(th, in, nil, width, blink)
	default:
		return blockPaint{}
	}
}

// The session log's own wording (layout.md, "The start-up box"): "✦ Session log (4 notes)", "(1
// note)" for one, and each note a "· <text>" row hung two columns in beneath the header.
const (
	sessionLogLabel  = "Session log"
	sessionLogNoun   = "note"
	sessionLogMarker = "  · "
)

// renderSessionLog paints the start-up session log, the third block that folds to its HEADER alone
// (docs/layout/tool-layout.md). Collapsed it is its counted header in the Tasks card's grammar —
// "✦ Session log (4 notes) ▶" and nothing beneath, no note row and no "+N more lines", the count
// saying what the fold holds; open, the header's ▼ is the fold and every note is its own row,
// uncapped and with no see-less footer, in the tone an expanded block's body wears. A note is one
// paragraph — the log's sink folded its hard breaks ([transcript.addLogNote]) — soft-wrapped
// to the width and hung at its text column.
//
// It is its own painter rather than a task_list-shaped tool card on purpose: the card's fold is the
// one every task card shares (toolView.collapsesToHeader — a click on any of them flips them all and
// writes `ui.task-list-open`), where this fold is the log's own, per-block and session-only. So every
// row it paints is the plain block toggle (targetHeader), which reaches [transcript.toggleExpanded]
// and nothing else ([Model.toggleBlockAt]).
func renderSessionLog(th theme, notes []string, width int, expanded bool) blockPaint {
	label := th.toolLabel.Render(sessionLogLabel) +
		" " + th.toolIndicator.Render("("+plural(len(notes), sessionLogNoun)+")") +
		" " + th.toolIndicator.Render(stateIndicator(th, expanded))
	var out blockPaint
	out.add(hangingWrap(th, th.toolHeader, th.glyphs.assistant+" ", label, width), targetHeader)
	if !expanded {
		return out
	}
	tone := detailTone(th, expanded)
	for _, note := range notes {
		out.add(hangingWrap(th, tone, sessionLogMarker, note, width), targetHeader)
	}
	return out
}
