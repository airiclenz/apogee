package tui

import tea "charm.land/bubbletea/v2"

// The drain of a partial paint ([transcript.tailView]): once a cold repaint has laid only the
// transcript's tail window, the blocks above it are painted into the paint cache a chunk at a time,
// one [paintDrainMsg] per chunk, and the chain ends in the full repaint ([Model.completePaint]),
// which then finds every cacheable block in the cache. Each chunk is its own Update, so a key or a
// token queued behind the drain folds between two chunks rather than behind the whole scrollback.
// No clock paces it: the next message is sent the moment a chunk is painted.

// drainChunkBlocks is how many blocks one drain message may draw into the paint cache.
const drainChunkBlocks = 16

// paintStash is the identity of the paint on screen as a drain sees it: the frame key the lines were
// laid under, less its pure-append counter, and the origin they were laid against
// ([Model.painted], [Model.paintedOrigin]). The pure-append counter is left out because a
// stream-only splice keeps a partial paint partial and every block above its preview as it was
// ([Model.splicedPaint]): a drain serves the spliced stash as it served the one before.
type paintStash struct {
	key    frameKey
	origin paintOrigin
}

// paintDrain is the drain chain in flight: the partial stash it serves and the sequence number its
// messages carry. A chain whose stash is the zero value serves nothing, and a message whose sequence
// number is not the Model's belongs to a chain a later one replaced.
type paintDrain struct {
	stash paintStash
	seq   uint64
}

// paintDrainMsg is one step of the drain chain: the stash and sequence number of the chain it
// belongs to, the block heads of the transcript that stash was laid from — enumerated by the first
// step (hasHeads), and only read after it — and the index into heads where the next chunk starts.
type paintDrainMsg struct {
	stash    paintStash
	seq      uint64
	hasHeads bool
	heads    []walkHead
	next     int
}

// paintStash reads the identity of the paint on screen.
func (m Model) paintStash() paintStash {
	key := m.painted
	key.streamGen = 0
	return paintStash{key: key, origin: m.paintedOrigin}
}

// sendDrain is the Cmd that delivers msg at once.
func sendDrain(msg paintDrainMsg) tea.Cmd {
	return func() tea.Msg { return msg }
}

// drainAfterFold is the last step of Update's deferred tail ([Model.Update]): after the frame has
// settled ([settleFrame]), a partial paint no drain chain serves yet starts one. It reads the stash
// the settle left, so a fold whose repaint laid the tail paint — a resize, a cut — arms the drain in
// the same Update, and a fold that left the served stash in place arms nothing.
func drainAfterFold(next tea.Model, cmd tea.Cmd) (tea.Model, tea.Cmd) {
	m, ok := next.(Model)
	if !ok || !m.paintPartial {
		return next, cmd
	}
	stash := m.paintStash()
	if m.drain.stash == stash {
		return m, cmd
	}
	m.drain = paintDrain{stash: stash, seq: m.drain.seq + 1}
	return m, tea.Batch(cmd, sendDrain(paintDrainMsg{stash: stash, seq: m.drain.seq}))
}

// foldPaintDrain takes one step of the drain chain msg belongs to. A message of a replaced chain is
// dropped. So is one whose stash is no longer the partial paint on screen — a gesture or a detached
// full walk completed it, a resize or a cut laid another — and the chain is retired, so the tail
// arms a fresh one for whatever partial paint stands now ([drainAfterFold]). Otherwise the step
// draws the next chunk of blocks into the cache and sends the next message, or, once every block
// head has been passed, lays the full paint over the partial one.
func (m Model) foldPaintDrain(msg paintDrainMsg) (tea.Model, tea.Cmd) {
	if msg.seq != m.drain.seq {
		return m, nil
	}
	if !m.paintPartial || msg.stash != m.paintStash() {
		m.drain.stash = paintStash{}
		return m, nil
	}
	if msg.hasHeads && msg.next == len(msg.heads) || m.transcript.paintOrigin() != m.paintedOrigin {
		// Every block is drawn, or the cache was cut or swapped under an unchanged frame key, so no
		// chunk drawn into it can serve this stash: the full paint is laid now.
		m.drain.stash = paintStash{}
		m.completePaint()
		return m, nil
	}
	width, blink := max(1, m.transcriptWidth()), m.liveStarBlink()
	if !msg.hasHeads {
		msg.heads, msg.hasHeads = m.transcript.walkHeads(width, blink, m.transcript.paintRoot()), true
	}
	msg.next = m.transcript.paintAhead(m.th, width, blink, msg.heads, msg.next, drainChunkBlocks)
	return m, sendDrain(msg)
}

// paintAhead draws into the paint cache the blocks of heads from index from on that it does not
// hold, at most chunk of them, and returns the index the next chunk starts at — len(heads) once
// every head has been passed. A block the cache holds under the key it would be laid under now is
// passed without a draw, and so is one of a kind the cache never stores: the full walk draws that
// one again whatever is done here ([paintCache.lookup], entryKindRules.cacheable).
func (t *transcript) paintAhead(th theme, width int, blink bool, heads []walkHead, from, chunk int) int {
	root := t.paintRoot()
	var records []paintInput
	drawn := 0
	for k := from; k < len(heads); k++ {
		if drawn == chunk {
			return k
		}
		head := heads[k].head
		block := t.resolveBlock(head, root.painted(&t.entries[head]), width, blink, root, records)
		records = block.ins
		key := block.key(th, width, blink, root)
		if !key.kind.cacheable() || t.paints.holds(head, key) {
			continue
		}
		t.paintBlock(head, key, func() blockPaint { return block.draw(th) })
		drawn++
	}
	return len(heads)
}

// holds reports whether the cache keeps a paint for head under key, without counting a hit or a
// miss: the drain asks it to pass the blocks the tail paint already laid ([transcript.paintAhead]).
func (c *paintCache) holds(head int, key paintKey) bool {
	if c == nil {
		return false
	}
	row, ok := c.rows[head]
	return ok && row.key == key
}
