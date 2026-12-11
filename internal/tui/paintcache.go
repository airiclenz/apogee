package tui

// ----------------------------------------------------------------------------
// The block-paint cache (streaming render performance)
// ----------------------------------------------------------------------------
//
// [transcript.renderView] repaints the whole scrollback on every repaint, and while a reply
// streams a repaint happens for every batch of tokens the sink delivers — so a settled block
// twenty messages up was re-parsed as markdown, re-styled and re-wrapped dozens of times a
// second for a paint that never changed a byte. This is the memo that stops that: one
// [blockPaint] per block, keyed by everything the paint depends on, so a steady-state repaint
// costs the LIVE TAIL rather than the whole history.
//
// It is a VALIDATION cache, not an invalidated one: nothing in the transcript notifies it. The
// mutators (addToolResult, setExpanded, the appenders) stay exactly as they were, and a paint
// whose inputs moved is simply not found — the key it was stored under no longer matches the key
// the render computes. That is the whole safety argument, and it holds only as long as the key
// really does name every input, which is what [paintKey] documents field by field.
//
// The one input a key cannot name is the CONTENT of an entry, so the cache leans on the
// transcript's own shape: entries are append-only and their content is immutable once committed
// (transcript.go). The two exceptions are handled rather than assumed — an entry whose innards are
// rewritten in place flips a flag in the same breath — `done` (transcript.addToolResult,
// schedule.foldScheduleEvent) or, for a delegation whose report arrives on its finished phase ahead
// of that pairing, `phase` (transcript.addSubAgentPhase) — which the key reads; and
// transcript.refreshStartup rewrites
// entries[0].startup with NO flag change at all, which is why an entryStartup block is never
// cached — and a Workflow item's run head (entryWorkflowItem) is never cached either, because the
// item's receipt rewrites its card after the phase and done bits the key reads may have settled.
// The remaining case is wholesale replacement — transcript.reset drops every entry and the caller
// re-fills the list inside the same Update — and reset clears the cache outright, because a head
// index that is re-used by a different session's entry would otherwise match a key that is no
// longer about it.
//
// "Append-only" is the standing shape and no longer the whole of it: a concurrent fan-out's entries
// are placed at the end of their own RUN rather than at the end of the list (transcript.place, ADR
// 0039), which moves every later entry one index up. That is the same "index i is a different block
// now" hazard as a truncation, and it is answered the same way — dropFrom, from the insertion point.
//
// Storage is a POINTER on the transcript for the reason the entries backing array is shared: the
// Bubble Tea Model is copied by value on every Update (ADR 0011), so a cache held by value would
// be a fresh empty cache in every copy and would never hit. Every copy of the Model points at the
// one cache and writes through it, exactly as setExpanded writes through the entries slice. Its
// methods are all nil-receiver-safe, so a hand-built transcript (every test that writes
// `&transcript{}`) simply renders uncached, and a cold render is always available as the oracle a
// warm one is checked against.

import (
	"strconv"

	"github.com/airiclenz/apogee/internal/domain"
)

// entryState is the half of one entry a painter reads that MOVES: the view flags a click flips, the
// pairing that lands a result, and the reading a delegation folds in while its child works. It is
// stated apart from the content beside it because it is exactly the half [paintKey] has to name —
// the cache's whole safety argument (the banner above) is that everything ELSE a painter reads is
// immutable once committed, so a fact landing here is a fact the key packs (spanFlags, spanFills)
// and a fact landing beside it in [paintInput] is one the transcript's append-only shape covers.
type entryState struct {
	expanded     bool                 // view-only block state: false = collapsed (entry.expanded)
	done         bool                 // the call has been paired with its result (entry.done)
	typeExpanded bool                 // view-only state of the type row this entry heads in a super-group
	phase        domain.SubAgentPhase // a delegation head's lifecycle phase, as its child reported it

	// the head of a sub-agent run only: the child's frozen context reading and the model it ran on
	// where that was not the session's own (entry.ctxUsed, entry.ctxLimit, entry.ctxModel)
	ctxUsed  int
	ctxLimit int
	ctxModel string

	// the head of a sub-agent run only: the step cap the child runs under and the ask that was
	// clamped to it (entry.stepCap, entry.capRequested), worn by the running row alone
	// (subAgentStepCap). Neither is a term of the key: both land on the head in the one fold that
	// flips its phase to started (transcript.addSubAgentPhase), so the phase bit spanFlags already
	// packs turns the key over in the same breath, and nothing moves them afterwards.
	stepCap      int
	capRequested int
}

// paintInput is one entry as a PAINTER may see it: exactly the fields the block painters are
// allowed to read, and never the entry itself — the entries backing array is shared by every copy
// of the Model (ADR 0011), so a painter is handed what it needs to draw and nothing it could write
// through — the discipline memberFlags and superRunViews already followed one field at a time, now
// stated once for every field a painter has.
//
// The line it draws is the one [transcript.renderView] already stands on: the WALK reads the entries
// — where a block ends is a question about the list (toolBlockAt, subAgentSpan) — and everything
// downstream of a block's boundaries reads this record instead.
//
// It is also what turns [paintKey]'s completeness from a remembered rule into a compile-visible
// decision. A painter can paint no fact that is not stated here, and a fact stated here arrives
// through [entry.painted]'s unkeyed literal, which stops compiling until the new field is filled in
// — at the one place where "does this move?" has to be answered, next to the two halves that answer
// it: content the append-only rule covers, state the key must pack.
type paintInput struct {
	kind       entryKind
	depth      int
	text       string
	tool       toolView
	skillSpans []skillSpan
	// a sent user block's images, named on its "attached:" row (renderUserBlock). No term of the
	// key: set once at commit and never moved, so the append-only rule covers it
	images    []imageMark
	presented presentedView
	startup   startupView
	// a workflow block's view (workflowblock.go) — live, or replayed from a record that kept it —
	// from which its stage rows are painted; the zero value on every other kind, and on a block
	// replayed from an older record, which paints its text.
	// It is no term of the key: the kind is never cached (entryKindRules)
	workflowView workflowView
	// the session log's notes (transcript.addLogNote), from which its rows are painted; nil
	// on every other kind. No term of the key, for workflowView's reason: the kind is never cached
	notes []string

	// the mutable half, EMBEDDED so a painter reads in.expanded exactly as it read e.expanded and
	// the key can be derived from precisely this much of the record
	entryState
}

// painted states one entry as the painters' input record. The literal is deliberately UNKEYED: a
// field added to either record fails to compile here until it is stated, which is the mechanism the
// record exists for (see [paintInput]). The receiver is a pointer so asking it copies the record
// out and nothing more: an entry is larger than the record it states.
func (e *entry) painted() paintInput {
	return paintInput{
		e.kind, e.depth, e.text, e.tool, e.skillSpans, e.images, e.presented, e.startup, e.workflow, e.notes,
		entryState{e.expanded, e.done, e.typeExpanded, e.phase, e.ctxUsed, e.ctxLimit, e.ctxModel,
			e.stepCap, e.capRequested},
	}
}

// headsRun is [entry.headsRun] asked of the record instead of the entry — the same two fields, read
// where a painter can reach them, so the block and the entry carrying it cannot disagree about what
// a delegation is.
func (in paintInput) headsRun() bool {
	return (in.kind == entryToolCall && in.tool.headsRun()) || in.kind == entryWorkflowItem
}

// paintKey is everything one block's paint depends on besides the immutable content of its
// entries. Two renders that compute the same key MUST produce the same lines and the same target
// marks; a field missing here is a stale paint on screen, so the list is deliberately generous —
// depth and kind are derivable from the entries the key already covers, and are named anyway
// because the cost of naming them is a struct field and the cost of omitting one is a wrong frame.
//
// Its per-entry terms are derived from [paintInput] and from nothing else (blockKey, spanFlags,
// spanFills): the record states what a painter may read, so "is this list complete?" is answered by
// reading one struct rather than by remembering what five painter files touch. The walk reads the
// same terms off the entries in place ([blockKeyOver]) rather than stating a record per covered
// entry first, and each term is packed by the one helper both forms share ([stateFlag],
// [appendFill]), so the two cannot come to disagree about what a term is.
//
// It is a comparable struct compared with ==: every field is a scalar or a string, which is what
// lets the whole check be one equality test rather than a walk.
type paintKey struct {
	shape blockShape // which painter branch drew it
	kind  entryKind  // the head entry's kind — the branch renderEntryLines takes, and the cacheability gate
	depth int        // the sub-agent nesting level the block is railed at
	width int        // the width the block was wrapped to

	// measure is the display-width authority the paint was laid out with (width.go). It is one of
	// the two parts of [theme] this key NAMES, beside padPrompts: the terminal's mode-2027
	// answer switches it from WcWidth to GraphemeWidth mid-session (model.go, tea.ModeReportMsg),
	// which re-wraps everything, and the key would otherwise serve paints wrapped by the other
	// method.
	//
	// The COLOURS move too, and so do the GLYPHS, and neither is named here. A colour-scheme switch
	// rebuilds every style at once (ADR 0040) and a `ui.glyphs` switch swaps every drawn mark
	// (theme.glyphs) — the "theme changes" cases this comment used to say did not exist — and the
	// alternative it named is the one taken for both: the switch CLEARS the cache outright
	// (applyUIPref — applyColorScheme, and tellGlyphs) rather than growing this key
	// into a full theme identity. That keeps a steady-state repaint comparing four scalars and a
	// string, and it is sound for the same reason transcript.reset's clear is: after it, nothing
	// memoised in the previous palette or the previous marks remains to be found.
	measure widthAuthority
	// padPrompts is the other part of [theme] this key names, for the same reason: the terminal's
	// colour-profile answer switches it mid-session (model.go, tea.ColorProfileMsg), and a prompt
	// block painted with its half rows is a different paint from the same block without them.
	padPrompts bool

	// root is the run the paint was rooted at ([transcript.setRoot], render.go), and the zero value
	// is the whole transcript. It is named because a rooted paint of the SAME entry is a different
	// picture of it: every row is rebased to the root's depth, so the block loses its rail and is
	// wrapped to the wider column that leaves. Two roots never key a stored row apart by index alone
	// — a row is stored by head index, and the same entry has one — so without this a view opened on
	// a child would serve the railed paint the top level had left behind for it.
	root runRef
	// stage is the workflow stage a stage view's paint lists ([transcript.setStage]), the zero value
	// everywhere else. A stage view is rooted at the run its workflow stands in — the same root as the
	// level beneath it — so the root alone would serve an item row the paint of that other level.
	stage stageLevel

	span  int    // how many entries the paint covers — a run that grew a member is a different block
	live  bool   // whether the block still holds an open call (blockState.live), which is what makes the star blink
	blink bool   // the frame's star phase, folded in ONLY while live — a settled block paints identically at either phase
	flags string // one byte per covered entry: bit 0 expanded, bit 1 done, bit 2 typeExpanded (spanFlags)

	// large and folded are a Tools umbrella's fold, and nothing else's: whether the umbrella has
	// more type rows than the threshold ([transcript.umbrellaIsLarge]) and whether it stands shut to
	// its header line — settled and untouched under auto-collapse first, else under the shared
	// preference (transcript.toolsOpen) when large, on its head entry's own flag
	// (entry.folded) when small, one RESOLVED answer either way
	// ([transcript.blockFoldBy], reaching the key as fold.folded). A settle moves it with no flag
	// flipped on the umbrella's own entries — a later entry appended past it, the Turn's end — which
	// is one more reason it is keyed as the answer rather than its inputs. Neither rides spanFlags, the
	// small fold's head flag deliberately included: both are named as the facts the paint moves on
	// rather than as the facts they are derived from, because the shared preference and the
	// threshold move a LARGE umbrella's fold with no entry flag flipped and no entry appended — a
	// `/settings` edit of the threshold under a shut preference carries an umbrella across the
	// line — and a key that missed it would serve a header wearing the wrong glyph over rows it no
	// longer shows, or none where it now shows them. The small fold rides the same slot so both
	// shapes' folds are keyed from one place.
	large  bool
	folded bool

	// The context readings of the entries this paint covers, which a collapsed delegation states on
	// its summary line (subAgentFill). They are the one input that moves with NO other movement the
	// key can see: a UsageEvent appends no entry, extends no span and flips no flag, so a run whose
	// delegate just reported would otherwise keep serving the previous figure until its next tool
	// call. Both halves of each reading are named because both are painted, and the limit moves on
	// its own when the window rebinds under a run that has not reported since.
	//
	// It covers every entry rather than only the head because a block can now state more than one
	// reading: a folded group of delegations paints one summary line per member
	// (renderSubAgentGroup), and a reading landing on the second of them moves no field of the
	// first (spanFills).
	fills string
}

// spanFlags packs the per-entry view state the painters read — expanded, done, the type row's own
// typeExpanded, and a delegation's lifecycle phase — into one comparable string, one byte per entry.
// Those four are the flag-shaped fields of [entryState] — the record's own statement of what one
// entry can move — and the readings beside them are packed by [spanFills], having values rather than
// bits. The phase takes two bits rather than one because it has three states and each is a different paint:
// a delegation not yet started, one running, and one whose child has reported ahead of the group's
// result burst (entry.phase). Every per-entry view FACT
// belongs here, whether or not a painter reads it yet — the one exception is a small umbrella's
// head fold (entry.folded), which reaches the key as [paintKey.folded], the slot a large
// umbrella's fold already travels in: a state a key ignores is a stale paint served
// after a click that changed something, and that is a failure no golden can see, since the paint it
// asserts is the one the painter would have produced anyway.
//
// It is a string rather than a bitmask because a folded tool run or a sub-agent span has no fixed
// length, and a mask that silently stopped covering the 65th entry of a span would be a stale paint
// rather than a missed optimisation. A one-entry span (the
// overwhelmingly common case) converts through the runtime's single-byte string table and so costs
// no allocation.
func spanFlags(ins []paintInput) string {
	b := make([]byte, len(ins))
	for i := range ins {
		b[i] = stateFlag(ins[i].expanded, ins[i].done, ins[i].typeExpanded, ins[i].phase)
	}
	return string(b)
}

// entryFlags is [spanFlags] read off the entries a block covers in place, one byte per entry, so a
// block covering a collapsed run's whole span keys without stating a record per hidden entry.
func entryFlags(entries []entry) string {
	b := make([]byte, len(entries))
	for i := range entries {
		e := &entries[i]
		b[i] = stateFlag(e.expanded, e.done, e.typeExpanded, e.phase)
	}
	return string(b)
}

// stateFlag packs one entry's view flags and lifecycle phase into its [spanFlags] byte: bit 0
// expanded, bit 1 done, bit 2 typeExpanded, bit 3 a started delegation and bit 4 a finished one.
func stateFlag(expanded, done, typeExpanded bool, phase domain.SubAgentPhase) byte {
	var f byte
	if expanded {
		f |= 1
	}
	if done {
		f |= 2
	}
	if typeExpanded {
		f |= 4
	}
	switch phase {
	case domain.SubAgentStarted:
		f |= 8
	case domain.SubAgentFinished:
		f |= 16
	}
	return f
}

// spanFills packs the context readings of the entries a paint covers into one comparable string:
// each reading as "<offset>:<used>/<limit>@<model>;", and nothing at all for an entry that carries
// none. It is [spanFlags]' shape for a fact that is a group of values rather than a bit — the same
// reason that one is a string: a block's span has no fixed length, and a key that stopped covering
// the members past some bound would be a stale paint rather than a missed optimisation.
//
// The model belongs in the key because it is a CELL of the same summary line (subAgentSummary) and
// it does not always move with the numbers: a maintenance reading names the child's model while
// leaving its fill exactly where it stood, so a key covering only the pair would hold a paint that
// has lost a cell. It is also why an entry earns a term with the model alone.
//
// The overwhelmingly common block carries no reading anywhere (only a delegation's head does), and
// answers "" without allocating.
func spanFills(ins []paintInput) string {
	var b []byte
	for i := range ins {
		b = appendFill(b, i, ins[i].ctxUsed, ins[i].ctxLimit, ins[i].ctxModel)
	}
	return string(b)
}

// entryFills is [spanFills] read off the entries a block covers in place.
func entryFills(entries []entry) string {
	var b []byte
	for i := range entries {
		e := &entries[i]
		b = appendFill(b, i, e.ctxUsed, e.ctxLimit, e.ctxModel)
	}
	return string(b)
}

// appendFill appends the [spanFills] term of the entry at offset at — "<offset>:<used>/<limit>@<model>;"
// — or nothing when it carries no reading.
func appendFill(b []byte, at, used, limit int, model string) []byte {
	if used <= 0 && limit <= 0 && model == "" {
		return b
	}
	b = strconv.AppendInt(b, int64(at), 10)
	b = append(b, ':')
	b = strconv.AppendInt(b, int64(used), 10)
	b = append(b, '/')
	b = strconv.AppendInt(b, int64(limit), 10)
	b = append(b, '@')
	b = append(b, model...)
	return append(b, ';')
}

// paintRow is one memoised block: the paint, and the key it was painted under. The key is stored
// WITH the paint rather than used as the map's own key so a head index holds at most one row —
// a block whose state moved replaces its row instead of leaving the old one to accumulate.
type paintRow struct {
	key   paintKey
	paint blockPaint
}

// paintCache is the memo itself: rows by HEAD ENTRY INDEX — the index renderView stamps onto the
// block's click surface, and the only index a multi-entry block has that is its own.
//
// hits and misses are unexported diagnostics for the tests that pin the reuse property (the point
// of the cache is not that the output is right — a cold render proves that — but that the second
// render did not repaint what did not move), and so are uncached — the misses that were a kind the
// cache never stores, so hits + misses − uncached is the cacheable blocks a paint laid — and walks,
// the paints that walked the transcript at all (a stream-only splice walks none). Nothing in
// production reads them.
type paintCache struct {
	rows     map[int]paintRow
	hits     int
	misses   int
	uncached int
	walks    int
	// segments is how many segments the last paint through this cache laid into its block-to-row
	// index ([paintedSegment]): the size the next paint's index is allocated at ([paintCache.indexCap]),
	// so a repaint of an unchanged scrollback allocates its index once rather than regrowing it
	// segment by segment. A capacity hint and nothing more: no paint reads it for its rows.
	segments int
	// laidRows is how many rows the last paint through this cache laid: the size the next paint's row
	// slices — lines, targets, cells, pads, padSeps — are allocated at ([paintCache.rowCap]), so a
	// repaint of an unchanged scrollback allocates each once rather than regrowing it row by row.
	// A capacity hint like segments, and nothing more.
	laidRows int
	// cuts counts every [paintCache.clear] and [paintCache.dropFrom] — each says the rows a head
	// index named can no longer be trusted for it — and not renderView's own prune, which drops only
	// rows past the end of the list (adr-0040-amend-1210). A paint stashes the count it was laid at
	// ([paintOrigin]), and a repaint that finds it moved takes the full walk rather than keeping any
	// row the paint on screen holds ([transcript.relayView]).
	cuts uint64
	// liveStarScans counts the walks [transcript.hasLiveStar] made of the transcript this cache
	// paints — a diagnostic beside hits and misses, held here because the cache is the one place
	// every copy of the Model writes through (a count on the transcript itself would be lost with
	// the copy a value receiver scanned on). Nothing in production reads it.
	liveStarScans int
	// preview is the streaming preview's segment memo ([segmentMemo]): the live buffer is no entry
	// and its text moves every frame, so no row above can serve it, and it is drawn segment by
	// segment through this instead. It keeps its own counters and never touches hits, misses or
	// uncached, which count block paints. [paintCache.clear] empties it with the rows.
	preview *segmentMemo
}

// scannedLiveStar counts one walk of [transcript.hasLiveStar]; a nil cache counts nothing.
func (c *paintCache) scannedLiveStar() {
	if c != nil {
		c.liveStarScans++
	}
}

// newPaintCache returns a ready cache. Production builds one in newModel and hands it to the
// transcript, and a watch builds a second for the watched view while the first stays with the
// parked session (watch.go, enterWatch); everything else runs against a nil cache and renders cold.
func newPaintCache() *paintCache {
	return &paintCache{rows: make(map[int]paintRow), preview: newSegmentMemo()}
}

// previewSegments is the memo the streaming preview's markdown is drawn through, and nil — draw
// every segment — for a nil cache.
func (c *paintCache) previewSegments() *segmentMemo {
	if c == nil {
		return nil
	}
	return c.preview
}

// lookup returns the paint stored for this head index when it was stored under this exact key, and
// counts the outcome. A nil cache answers "no" without counting: it is not missing, it is absent.
func (c *paintCache) lookup(head int, key paintKey) (blockPaint, bool) {
	if c == nil {
		return blockPaint{}, false
	}
	if row, ok := c.rows[head]; ok && row.key == key {
		c.hits++
		return row.paint, true
	}
	c.misses++
	return blockPaint{}, false
}

// store memoises a freshly painted block. The paint's slices are handed over whole and are never
// written to again — renderView copies elements OUT of a block (appendBlock) and never appends to
// one — so the stored value stays valid however many renders reuse it.
func (c *paintCache) store(head int, key paintKey, paint blockPaint) {
	if c == nil {
		return
	}
	c.rows[head] = paintRow{key: key, paint: paint}
}

// miss records a block that was painted without consulting the cache at all (an uncacheable kind),
// so the counters stay an honest account of "paints this render performed".
func (c *paintCache) miss() {
	if c != nil {
		c.misses++
		c.uncached++
	}
}

// prune drops every row whose head index no longer addresses an entry. It is the truncation guard:
// a row past the end is a row about a transcript that no longer exists.
func (c *paintCache) prune(entries int) {
	if c != nil {
		c.drop(entries)
	}
}

// dropFrom drops every row at or after index — every row whose head entry has just stopped being
// the entry it was memoised about. It is the guard for the one movement the validation key cannot
// see: [transcript.place] INSERTS a delegated entry at the end of its own run rather than at the
// end of the list (ADR 0039), and everything from that point on has shifted one index up, so a row
// left behind would be served for a block it is no longer about — with nothing in the key to
// notice, since two blocks of the same kind, depth, width and state key identically.
//
// It is the same cut prune makes, which is why both are stated in terms of [paintCache.drop]: a
// truncation is an insertion's mirror, and both are "index i means something else now". Unlike
// prune it is counted as a cut ([paintCache.cuts]): the rows the paint on screen holds from index on
// are about other entries now, so the next repaint lays the whole transcript again.
func (c *paintCache) dropFrom(index int) {
	if c == nil {
		return
	}
	c.cuts++
	c.drop(index)
}

// drop deletes every row at or after index: the cut prune and dropFrom share.
func (c *paintCache) drop(index int) {
	for head := range c.rows {
		if head >= index {
			delete(c.rows, head)
		}
	}
}

// indexCap is the capacity a paint's block-to-row index is allocated at: the segments the last
// paint laid, with room for one more block and a preview beside them, and 0 — let the index grow
// — for a nil cache or a cache no paint has gone through.
func (c *paintCache) indexCap() int {
	if c == nil || c.segments == 0 {
		return 0
	}
	return c.segments + 2
}

// rowCap is the capacity a paint's row slices are allocated at: the rows the last paint laid, and
// 0 — let the slices grow — for a nil cache or a cache no paint has gone through. A paint that
// outgrows it, a new block or a longer preview, grows each slice once by append.
func (c *paintCache) rowCap() int {
	if c == nil {
		return 0
	}
	return c.laidRows
}

// laid records how many segments a paint laid into its index and how many rows it laid, for the
// next paint's [paintCache.indexCap] and [paintCache.rowCap], and counts the walk that laid them.
func (c *paintCache) laid(segments, rows int) {
	if c != nil {
		c.segments = segments
		c.laidRows = rows
		c.walks++
	}
}

// sizes is the segments and rows the last paint through this cache laid ([paintCache.laid]), 0 and 0
// for a nil cache.
func (c *paintCache) sizes() (segments, rows int) {
	if c == nil {
		return 0, 0
	}
	return c.segments, c.laidRows
}

// keepSizes puts back the segment and row counts a paint read off [paintCache.sizes] before a walk
// that laid fewer — a tail paint ([transcript.tailView]) — so the next paint is still allocated at
// the full paint's size. The walk itself stays counted.
func (c *paintCache) keepSizes(segments, rows int) {
	if c != nil {
		c.segments = segments
		c.laidRows = rows
	}
}

// clear empties the cache. transcript.reset calls it, and that is the whole of the wholesale-
// replacement guard: /clear and a session switch both drop every entry and re-fill the list before
// anything renders again, so pruning against the entry COUNT would not notice that index 3 is now a
// different conversation's message. The counters are left alone — they measure the cache's
// lifetime, not one session's. It is counted as a cut ([paintCache.cuts]), so the repaint after it
// takes the full walk. The preview's segment memo is emptied with the rows: a colour-scheme or
// glyph switch clears through here too (applyColorScheme, tellGlyphs), and a segment drawn in the
// outgoing palette or marks must not be served after it.
func (c *paintCache) clear() {
	if c == nil {
		return
	}
	c.cuts++
	clear(c.rows)
	c.preview.clear()
}

// cutCount is [paintCache.cuts], and 0 for a nil cache.
func (c *paintCache) cutCount() uint64 {
	if c == nil {
		return 0
	}
	return c.cuts
}

// segmentMemo is the streaming preview's markdown memo (render.go, previewBlock): the painted lines
// of every segment ([markdownSegments]) the last preview drew, so the next one — a sink flush later,
// the same reply a few tokens longer — draws only the segments whose source moved, typically the
// last, and serves the rest. Before it the whole preview window was parsed, styled and wrapped cold
// on every frame.
//
// Like the block rows it is a validation memo: a segment's paint is a function of its own lines, the
// fence state it starts in and the width alone (markdownSegments), so those, with the theme's
// measure, ARE its key ([appendSegmentKey]). The theme's colours and glyphs are covered as the block
// rows' are — a switch clears the cache and this memo with it ([paintCache.clear]). The width is the
// markdown body's own, inside the rail and the marker, so a delegate streaming at depth 1 never reads
// a depth-0 paint of the same text at the same frame width.
//
// Every render ends in a sweep that drops the rows it did not use: the window slides and the last
// segment grows on every frame, so a row the latest preview did not draw is about a text no longer
// on screen, and the memo stays one preview's size. drawn and served count the segments drawn and
// the ones served — diagnostics for the tests, which nothing in production reads.
type segmentMemo struct {
	rows map[string]*segmentRow
	// generation is the render in progress: every row it draws or serves is stamped with it, and
	// the sweep that ends the render drops every row stamped with an older one.
	generation uint64
	// key is the buffer each lookup's key is built in, reused so a served segment allocates nothing.
	key    []byte
	drawn  int
	served int
}

// segmentRow is one memoised segment paint and the render that last drew or served it.
type segmentRow struct {
	lines      []string
	generation uint64
}

// newSegmentMemo returns an empty memo.
func newSegmentMemo() *segmentMemo { return &segmentMemo{rows: make(map[string]*segmentRow)} }

// render returns seg's painted lines at width: the memo's row when it holds one under the same key,
// else a fresh draw (renderMarkdownSegment), which it keeps. The lines returned are shared with the
// memo and are never written to — the caller copies them out. A nil memo draws every time.
func (s *segmentMemo) render(th theme, seg mdSegment, width int) []string {
	if s == nil {
		return renderMarkdownSegment(th, seg, width)
	}
	s.key = appendSegmentKey(s.key[:0], th, seg, width)
	if row, ok := s.rows[string(s.key)]; ok {
		row.generation = s.generation
		s.served++
		return row.lines
	}
	lines := renderMarkdownSegment(th, seg, width)
	s.rows[string(s.key)] = &segmentRow{lines: lines, generation: s.generation}
	s.drawn++
	return lines
}

// sweep ends one render: it drops every row that render neither drew nor served, and starts the
// next generation. A nil memo has nothing to sweep.
func (s *segmentMemo) sweep() {
	if s == nil {
		return
	}
	for key, row := range s.rows {
		if row.generation != s.generation {
			delete(s.rows, key)
		}
	}
	s.generation++
}

// clear empties the memo; a nil memo is already empty.
func (s *segmentMemo) clear() {
	if s != nil {
		clear(s.rows)
	}
}

// appendSegmentKey appends seg's memo key at width to b: the width, the theme's measure and the
// fence state the segment starts in, then its lines joined by newlines. The fixed-shape prefix ends
// at ';' and no line holds a newline, so two different segments never share a key.
func appendSegmentKey(b []byte, th theme, seg mdSegment, width int) []byte {
	b = strconv.AppendInt(b, int64(width), 10)
	b = append(b, ',', '0'+byte(th.measure.method))
	if seg.inFence {
		b = append(b, '1')
	} else {
		b = append(b, '0')
	}
	b = append(b, ';')
	for i, line := range seg.lines {
		if i > 0 {
			b = append(b, '\n')
		}
		b = append(b, line...)
	}
	return b
}

// segmentKind says what laid one segment of a painted transcript down: a block the walk resolved and
// keyed, or one of the segments no block key names, which the paint contract re-lays by rule
// (adr-0040-amend-1210).
type segmentKind uint8

const (
	// segmentBlock is a block of the walk ([transcript.renderView]), laid under its [paintKey].
	segmentBlock segmentKind = iota
	// segmentPrompt is a rooted paint's prompt: the task the run was handed, painted as a user row.
	segmentPrompt
	// segmentPreview is the live buffer's preview ([transcript.previewBlock]).
	segmentPreview
	// segmentStage is one row of a stage view's walk: a round sub-header or an item row with its
	// earlier attempts ([transcript.paintStage]).
	segmentStage
)

// paintedSegment is one entry of a paint's block-to-row index (adr-0040-amend-1210): which rows of
// the paint ONE call of renderView's appendJoined laid down, and under what. The index lists every
// segment in row order, and with the rooted header (renderedTranscript.header) its rows partition
// the paint — header.count plus every segment's sep.count and rows.count is len(lines) — so a later
// repaint can replace the rows of one segment and keep the rest.
type paintedSegment struct {
	// head is the entry index the segment was laid at: a block's first entry, the run head of a
	// rooted prompt, the walk's index where the preview was reached.
	head int
	// key is the key a block was laid under, and the zero value for every other kind: the rows of a
	// segment no key names are re-laid on every incremental repaint.
	key paintKey
	// sep is the separator row above the segment — railJoin's spacer or ┊ closer, which belongs to
	// neither neighbour — and a span of count 0 where there is none: the first segment, or a seam a
	// padded prompt's half row stands in for (renderedTranscript.padSeps).
	sep userBlock
	// rows is the segment's own rows.
	rows userBlock
	// joinFrom, depth and closes are the seam above the segment as railJoin read it: the depth of the
	// block laid before it (an open span's tail hands the next seam its own, deeper depth), the depth
	// this segment is laid at, and whether it closes a delegation's span. The separator's depth is
	// railJoin's answer over them, so a seam re-laid on its own draws the row the walk drew.
	joinFrom, depth int
	closes          bool
	// kind says what laid the segment. It sits last, beside closes, so the two bytes share one word.
	kind segmentKind
}

// frameKey is [paintKey]'s twin one level up: everything the whole transcript paint depends on —
// every input of [transcript.renderView] and of the widget measure refreshViewport hands it —
// named as one comparable struct, so "is the paint on screen still the paint of this model?" is one
// `!=` at the end of every Update ([Model.settle]). Two models that compute the same key would
// render the same lines; a field missing here is a stale frame, so the list follows renderView's
// signature term for term rather than trusting a fold to have asked for its own repaint.
type frameKey struct {
	// generation is the transcript's write counter ([transcript.generation]): the entries, the live
	// buffer, the root and the fold seed, folded into one integer by the writers themselves — every
	// write but a pure append to the live buffer, which streamGen counts.
	generation uint64
	// streamGen is the transcript's pure-append counter ([transcript.streamGen]): a key that moved in
	// it alone moved only the preview's text, which is what lets the repaint splice the preview onto
	// the paint on screen instead of walking the scrollback ([Model.splicedPaint]).
	streamGen uint64
	// scheme, glyphs, measure and padPrompts are the theme's identity: the palette is rebuilt whole
	// on a scheme switch (applyColorScheme), the drawn marks swap on a `ui.glyphs` switch
	// (settingsApplyLocal), the measure moves on the terminal's mode-2027 answer (foldModeReport)
	// and the prompt padding on its colour-profile answer (Update's tea.ColorProfileMsg case). Those
	// four are everything about a theme that changes mid-session.
	scheme     string
	glyphs     glyphSet
	measure    widthAuthority
	padPrompts bool
	// width and showScrollbar are the column budget: the window's columns less the gutter the bar
	// reserves (layout()), which is the width renderView wraps to and the widget measures at.
	width         int
	showScrollbar bool
	// sidePanelWidth is the columns the side panel's column takes off that budget
	// ([Model.panelWidth]: its clamped width while it shows, 0 while it does not), so a show-mode
	// switch and a width change alike re-key. The column's CONTENT is no input of the transcript's
	// paint, so only its width is named here: a section showing or hiding repaints no line of the
	// scrollback.
	sidePanelWidth int
	// blink is the live star's phase, and only while some header is still live
	// (transcript.hasLiveStar): a settled transcript paints identically at either phase, so folding
	// the bare phase in would repaint the scrollback on every flip of an idle session's clock
	// (spinner.go, foldSpinnerTick — the tick only advances the phase; this field is its repaint).
	// The predicate is read through its generation memo ([transcript.liveStarAt]), so the ticks of
	// one generation walk the entries once between them, not once per key read. A flip moves no
	// layout input, so its repaint is re-laid against the paint on screen ([Model.relayBase]): a
	// settled block's key omits the phase and keeps its rows, and only the live blocks are laid.
	blink bool
	// backHint is the wording a rooted paint's breadcrumb advertises for esc ([Model.backHint]).
	backHint string
}

// layout is the key with the terms that move no block's place zeroed — the transcript's two write
// counters and the star's phase — leaving the layout inputs adr-0040-amend-1210 names: the width,
// the scheme, the glyphs, the measure, the prompt padding, the scrollbar, the side panel and the
// breadcrumb's back hint. Two keys whose layouts agree describe paints a repaint may re-lay block by
// block ([Model.relayBase]); the root and stage, folded into the generation here, are compared
// beside it ([paintOrigin]).
func (k frameKey) layout() frameKey {
	k.generation, k.streamGen, k.blink = 0, 0, false
	return k
}

// paintOrigin is what a paint was laid against beyond its [frameKey]: the run and the stage it was
// rooted at, which the frame key folds into the generation rather than naming, and the paint cache
// it went through with that cache's cut count ([paintCache.cuts]). refreshViewport stashes it beside
// the lines (Model.paintedOrigin); a repaint may keep rows of the paint on screen only while it is
// unchanged — a new root or stage, a swapped cache (a watch's entry or exit) or a cut since the
// paint all take the full walk ([Model.relayBase]).
type paintOrigin struct {
	root  runRef
	stage stageLevel
	cache *paintCache
	cuts  uint64
}

// paintOrigin reads the origin a paint laid now would stand on.
func (t *transcript) paintOrigin() paintOrigin {
	return paintOrigin{root: t.root, stage: t.stage, cache: t.paints, cuts: t.paints.cutCount()}
}

// frameKey reads the key the model stands at now — the value refreshViewport stashes beside the
// lines it just rendered (Model.painted), and the one settle and layout compare it against: layout
// keeps the stored lines and only re-seats the offset while the two agree ([Model.layout]).
func (m Model) frameKey() frameKey {
	return frameKey{
		generation:     m.transcript.generation,
		streamGen:      m.transcript.streamGen,
		scheme:         m.opts.UI.ColorScheme,
		glyphs:         m.th.glyphs,
		measure:        m.th.measure,
		padPrompts:     m.th.padPrompts,
		width:          m.width,
		showScrollbar:  m.opts.UI.ShowScrollbar,
		sidePanelWidth: m.panelWidth(),
		blink:          m.liveStarBlink() && m.transcript.liveStarAt(),
		backHint:       m.backHint(),
	}
}

// blockKey builds the key for the block these records are the input of — ins[0] alone for an
// ordinary entry, the whole folded run or the head plus its sub-agent span otherwise. It takes the
// very value the painter is handed ([paintRoot.appendInputs]) and reads nothing else about the
// transcript, which is what makes "the key names every input" checkable by reading one record
// rather than by remembering what five painter files touch. It is the RECORD path: the walk keys a
// block through [blockKeyOver], which must name exactly this key.
//
// live is the caller's because it is the PAINTER's own liveness rule and each branch has a
// different one (blockState.live); root is the caller's for the same reason one level up — it is a
// fact about the paint being composed rather than about the records, and the key names its run and
// its stage — and so is fold, the umbrella shape's own answer ([resolvedBlock.fold]); everything else
// is read off the records and the frame.
func blockKey(shape blockShape, ins []paintInput, th theme, width int, blink, live bool, root paintRoot, fold umbrellaFold) paintKey {
	return paintKey{
		shape:      shape,
		kind:       ins[0].kind,
		depth:      ins[0].depth,
		width:      width,
		measure:    th.measure,
		padPrompts: th.padPrompts,
		root:       root.ref,
		stage:      root.stage,
		span:       len(ins),
		live:       live,
		blink:      blink && live, // a settled block's paint does not depend on the phase; folding it in anyway would miss on every phase flip
		flags:      spanFlags(ins),
		fills:      spanFills(ins),
		large:      fold.large,
		folded:     fold.folded,
	}
}

// blockKeyOver is [blockKey] read off the entries a block covers in place — covers is the block's
// head entry first, as [paintRoot.appendInputs] would have stated it — so the walk keys every block,
// hit or miss, without copying a painter record per covered entry: a collapsed run or group covers
// every entry of its members' spans, and on a hit none of them is painted. The head's depth is
// rebased to the root here, as [paintRoot.rebase] would have rebased the record; every other term
// is the record path's own (TestDelegationKeysMatchTheRecordPath).
func blockKeyOver(shape blockShape, covers []entry, th theme, width int, blink, live bool, root paintRoot, fold umbrellaFold) paintKey {
	head := &covers[0]
	return paintKey{
		shape:      shape,
		kind:       head.kind,
		depth:      head.depth - root.depth,
		width:      width,
		measure:    th.measure,
		padPrompts: th.padPrompts,
		root:       root.ref,
		stage:      root.stage,
		span:       len(covers),
		live:       live,
		blink:      blink && live,
		flags:      entryFlags(covers),
		fills:      entryFills(covers),
		large:      fold.large,
		folded:     fold.folded,
	}
}

// umbrellaFold is a Tools umbrella's fold as the paint key names it and the painter draws it: large
// says the umbrella has more type rows than the threshold ([transcript.umbrellaIsLarge]) — the
// condition under which, unless auto-collapse holds it folded as settled, it obeys the shared
// preference rather than its own head flag — and folded says whichever rule it obeys has it shut to
// its header line ([transcript.blockFoldBy], [transcript.blockFolded]).
// The painter draws folded alone — every umbrella's header wears the fold's ▶/▼ and is a fold
// target whatever its size (renderSuperGroup) — while large names which fold that is, so the key
// still turns over when a threshold or preference edit carries the umbrella across the line.
// A Sub-agent or Skill group's first block carries its header fold in folded (render.go's
// resolveGroup), never large. Every other shape carries the zero value. It is one value rather
// than two bools because the two travel together from the shape decision to the key and the
// painter ([resolvedBlock.fold]).
type umbrellaFold struct {
	large  bool
	folded bool
}

// paintBlock is the cache's one entry point from the renderer: return the memoised paint when the
// key still matches, otherwise draw it and memoise the result. draw is a closure so the expensive
// call — the markdown parse, the styling, the wrap — is not made at all on a hit, which is the
// entire point.
//
// A paint it stores is stored MEASURED: its lines' widget widths are taken once, here, at the width
// the key names ([measuredCells]), so every repaint the row serves hands reserveWidgetCells the
// widths instead of the lines to measure again (render.go). It is stored BROKEN too: a line those
// widths count wider than the viewport the key's width is shown in ([storedBreakLimit]) is broken
// onto rows of its own here, by the reserve's own rule ([blockPaint.brokenAt]), so a repaint the row
// serves arrives with nothing left for the reserve to break. A paint that is never stored — an
// uncacheable kind, a block with no cache behind it — carries no widths, is broken by the reserve,
// and is measured as before.
func (t *transcript) paintBlock(head int, key paintKey, draw func() blockPaint) blockPaint {
	if !key.kind.cacheable() {
		t.paints.miss()
		return draw()
	}
	if paint, ok := t.paints.lookup(head, key); ok {
		return paint
	}
	paint := draw()
	if t.paints != nil {
		paint.cells = measuredCells(paint.lines, key.width)
		if limit := storedBreakLimit(key.width); limit > 0 {
			paint = paint.brokenAt(limit)
		}
	}
	t.paints.store(head, key, paint)
	return paint
}
