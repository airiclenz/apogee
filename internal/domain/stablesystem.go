package domain

import (
	"fmt"
	"slices"
	"strings"
)

// StableSystemMode is the `stable-system-message` key: whether the per-request context that would
// otherwise ride the system message moves to the conversation's tail, so the system message stays
// byte-identical within a session and a server's prompt cache keeps its prefix (ADR 0072).
//
// The zero value is off, so an embedder that states nothing sends what it always sent; the config
// layer resolves an absent key to [DefaultStableSystemMode].
type StableSystemMode string

const (
	// StableSystemAuto is on while the server a request goes to is a local one, and off otherwise.
	StableSystemAuto StableSystemMode = "auto"
	// StableSystemOn is on whatever the server.
	StableSystemOn StableSystemMode = "true"
	// StableSystemOff is off whatever the server.
	StableSystemOff StableSystemMode = "false"
)

// DefaultStableSystemMode is what a config that names no `stable-system-message:` resolves to: the
// key passed its bench on two local models and has no such evidence for a hosted one.
const DefaultStableSystemMode = StableSystemAuto

// stableSystemModes is the vocabulary [ParseStableSystemMode] accepts, in the order its error lists
// them.
var stableSystemModes = []StableSystemMode{StableSystemAuto, StableSystemOn, StableSystemOff}

// ParseStableSystemMode maps the key's canonical text onto a mode. "" ⇒ the default; an unknown
// value is an error naming the modes. The caller names the key it read the value from.
func ParseStableSystemMode(s string) (StableSystemMode, error) {
	if s == "" {
		return DefaultStableSystemMode, nil
	}
	if slices.Contains(stableSystemModes, StableSystemMode(s)) {
		return StableSystemMode(s), nil
	}
	names := make([]string, len(stableSystemModes))
	for i, mode := range stableSystemModes {
		names[i] = string(mode)
	}
	return "", fmt.Errorf("%q is not one of %s", s, strings.Join(names, ", "))
}

// Text is the mode as a settings row shows it: the zero value reads as the off it is.
func (m StableSystemMode) Text() string {
	if m == "" {
		return string(StableSystemOff)
	}
	return string(m)
}

// On reports whether the mode is on for a server that is, or is not, a local one.
func (m StableSystemMode) On(isLocalServer bool) bool {
	return m == StableSystemOn || (m == StableSystemAuto && isLocalServer)
}
