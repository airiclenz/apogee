package tui

import (
	"slices"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// ----------------------------------------------------------------------------
// The drain of a partial paint (paintdrain.go)
// ----------------------------------------------------------------------------

// drainStepLimit bounds how many drain messages a case below steps before it gives up: far more
// than the twelve-turn fixture's blocks divided by the chunk size, so only a chain that never ends
// reaches it.
const drainStepLimit = 1000

// drainMsgs is the drain messages cmd delivers.
func drainMsgs(cmd tea.Cmd) []paintDrainMsg {
	var drains []paintDrainMsg
	for _, msg := range cmdMsgs(cmd) {
		if drain, ok := msg.(paintDrainMsg); ok {
			drains = append(drains, drain)
		}
	}
	return drains
}

// onlyDrain is the one drain message cmd delivers, and fails when it delivers none or several.
func onlyDrain(t *testing.T, cmd tea.Cmd) paintDrainMsg {
	t.Helper()
	drains := drainMsgs(cmd)
	if len(drains) != 1 {
		t.Fatalf("the fold sent %d drain messages; want exactly one", len(drains))
	}
	return drains[0]
}

// drainedStep is one drain message stepped: the cache misses its fold made, and whether it sent the
// next message of the chain.
type drainedStep struct {
	misses int
	isLast bool
}

// drainAll steps m through the drain chain that starts with first until a fold sends no further
// drain message, and returns the model with every step's account.
func drainAll(t *testing.T, m Model, first paintDrainMsg) (Model, []drainedStep) {
	t.Helper()
	var steps []drainedStep
	for pending := []paintDrainMsg{first}; len(pending) > 0; {
		if len(pending) > 1 {
			t.Fatalf("drain step %d sent %d drain messages; want at most one", len(steps), len(pending))
		}
		if len(steps) == drainStepLimit {
			t.Fatalf("the drain did not end within %d messages", drainStepLimit)
		}
		misses := m.transcript.paints.misses
		var cmd tea.Cmd
		m, cmd = stepCmd(t, m, pending[0])
		pending = drainMsgs(cmd)
		steps = append(steps, drainedStep{misses: m.transcript.paints.misses - misses, isLast: len(pending) == 0})
	}
	return m, steps
}

// partialAfterResize is tailPaintModel with the tail-paint switch set, resized so its repaint lays
// the tail paint, and the drain message that resize armed.
func partialAfterResize(t *testing.T) (Model, paintDrainMsg) {
	t.Helper()
	m := tailPaintModel(t)
	m.canTailPaint = true
	m, cmd := stepCmd(t, m, tailResize)
	if !m.paintPartial {
		t.Fatal("setup: the resize did not lay a partial paint")
	}
	return m, onlyDrain(t, cmd)
}

// The drain paints the blocks above the tail a chunk at a time, never drawing more than the chunk
// size in one message, and ends in a full repaint every block of which the cache serves: the stash
// is then the full repaint's.
func TestDrainConvergesToAFullRepaint(t *testing.T) {
	t.Parallel()
	m, first := partialAfterResize(t)

	m, steps := drainAll(t, m, first)

	if m.paintPartial {
		t.Fatal("the drain ended with the paint still partial")
	}
	sameAsFullRepaint(t, "the drained paint", m)
	fullChunks := 0
	for i, s := range steps {
		switch {
		case s.isLast && s.misses != 0:
			t.Errorf("the closing full repaint missed the cache %d times; want every block served from it", s.misses)
		case s.misses > drainChunkBlocks:
			t.Errorf("drain step %d missed the cache %d times; want at most the chunk size %d", i, s.misses, drainChunkBlocks)
		case s.misses == drainChunkBlocks:
			fullChunks++
		}
	}
	if fullChunks < 2 {
		t.Errorf("%d drain steps drew a full chunk; want at least two, or the fixture proves no chunking", fullChunks)
	}
}

// The resize that lays a partial paint arms one drain for it, carrying that stash's identity; with
// the switch off the resize lays the full paint and arms nothing, and a fold that leaves the served
// partial paint in place arms no second chain.
func TestDrainIsArmedByTheRepaintThatLaysAPartialPaint(t *testing.T) {
	t.Parallel()

	t.Run("the resize lays a partial paint", func(t *testing.T) {
		t.Parallel()
		m, drain := partialAfterResize(t)

		if drain.stash != m.paintStash() || drain.seq != m.drain.seq {
			t.Error("the armed drain does not name the partial stash the resize laid")
		}
		m, cmd := stepCmd(t, m, tea.BlurMsg{})
		if !m.paintPartial || len(drainMsgs(cmd)) != 0 {
			t.Errorf("a fold over the served partial paint left partial = %t and sent %d drain messages; want partial and none",
				m.paintPartial, len(drainMsgs(cmd)))
		}
	})

	t.Run("the switch is off", func(t *testing.T) {
		t.Parallel()
		m := tailPaintModel(t)

		m, cmd := stepCmd(t, m, tailResize)

		if m.paintPartial || len(drainMsgs(cmd)) != 0 {
			t.Errorf("with the switch off the resize left partial = %t and sent %d drain messages; want neither",
				m.paintPartial, len(drainMsgs(cmd)))
		}
	})
}

// A resize that lands mid-drain lays a new partial paint and starts a new chain for it; the old
// chain's next message is dropped without touching the paint, and the new chain drains to the full
// repaint at the new width.
func TestDrainRestartsOnAResizeMidDrain(t *testing.T) {
	t.Parallel()
	m, first := partialAfterResize(t)
	m, cmd := stepCmd(t, m, first)
	stale := onlyDrain(t, cmd)

	m, cmd = stepCmd(t, m, tea.WindowSizeMsg{Width: 64, Height: 24})
	if !m.paintPartial {
		t.Fatal("setup: the second resize did not lay a partial paint")
	}
	fresh := onlyDrain(t, cmd)
	if fresh.seq == stale.seq || fresh.stash == stale.stash {
		t.Fatal("the resize mid-drain did not start a new chain for the new partial paint")
	}
	lines := m.lines
	m, cmd = stepCmd(t, m, stale)

	if len(drainMsgs(cmd)) != 0 || !m.paintPartial || !slices.Equal(m.lines, lines) {
		t.Errorf("the replaced chain's message sent %d drain messages and left partial = %t; want it dropped",
			len(drainMsgs(cmd)), m.paintPartial)
	}
	m, _ = drainAll(t, m, fresh)
	if m.paintPartial {
		t.Fatal("the new chain ended with the paint still partial")
	}
	sameAsFullRepaint(t, "the paint drained after the resize mid-drain", m)
}

// A drain message that arrives after its partial paint was completed some other way is dropped: no
// extra full repaint, and no further message.
func TestDrainDropsAMessageForACompletedStash(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		complete func(*testing.T, Model) Model
	}{
		{"a gesture completed it", func(t *testing.T, m Model) Model {
			return step(t, m, tea.KeyPressMsg{Code: tea.KeyPgUp})
		}},
		{"a detached full walk replaced it", func(t *testing.T, m Model) Model {
			m.detached = true
			return step(t, m, tea.WindowSizeMsg{Width: 64, Height: 24})
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m, drain := partialAfterResize(t)
			m = tc.complete(t, m)
			if m.paintPartial {
				t.Fatal("setup: the paint is still partial")
			}
			walks := m.transcript.paints.walks

			m, cmd := stepCmd(t, m, drain)

			if got := m.transcript.paints.walks - walks; got != 0 || len(drainMsgs(cmd)) != 0 {
				t.Errorf("the stale drain message walked the transcript %d times and sent %d drain messages; want neither",
					got, len(drainMsgs(cmd)))
			}
		})
	}
}
