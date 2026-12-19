package main

// The `prompt-recall:` switch over the recall store: what makes the key hold on disk while the
// prompt box keeps its ↑/↓ walk through the prompts of the running session.

import (
	"sync/atomic"

	"github.com/airiclenz/apogee/internal/tui"
)

// recallGate is the [tui.RecallHost] the TUI is handed: the workspace's recall store while
// `prompt-recall:` is on, and a host that reads and writes nothing while it is off. The renderer is
// given the gate either way, never a nil host: a nil one switches off the in-memory walk as well,
// and the key is about the file alone.
//
// It is live: set flips it on a `/settings` edit, and the next prompt sent is stored or not
// accordingly. Both methods run on the renderer's Cmd goroutines while set runs on another, hence
// the atomic. A nil gate is valid and stays off.
type recallGate struct {
	store tui.RecallHost
	on    atomic.Bool
}

// A gate is the prompt-recall seam the TUI drives.
var _ tui.RecallHost = (*recallGate)(nil)

// newRecallGate returns a gate over store, open when on is true. It touches no disk.
func newRecallGate(store tui.RecallHost, on bool) *recallGate {
	g := &recallGate{store: store}
	g.set(on)
	return g
}

// set opens the gate (on) or closes it (off). It deletes nothing: what the store already holds stays
// on disk until the user removes it.
func (g *recallGate) set(on bool) {
	if g == nil {
		return
	}
	g.on.Store(on)
}

// open reports whether the store may be touched now.
func (g *recallGate) open() bool { return g != nil && g.on.Load() }

// AppendPrompt records text in the store while the gate is open, and does nothing while it is closed.
func (g *recallGate) AppendPrompt(text string) error {
	if !g.open() {
		return nil
	}
	return g.store.AppendPrompt(text)
}

// LoadPrompts returns the store's prompts while the gate is open, and none while it is closed.
func (g *recallGate) LoadPrompts() ([]string, error) {
	if !g.open() {
		return nil, nil
	}
	return g.store.LoadPrompts()
}
