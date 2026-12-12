package security

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/airiclenz/apogee/internal/realpath"
)

// ----------------------------------------------------------------------------
// Path-safety guard (consolidated from the Phase-1 per-tool path-safety, P3.6)
// ----------------------------------------------------------------------------

// ErrPathEscape is returned when a path argument resolves to a location outside the
// workspace root. Callers match it (errors.Is) to surface a uniform "outside the
// workspace" message rather than leaking the resolved absolute path's structure.
var ErrPathEscape = errors.New("security: path resolves outside the workspace root")

// ErrRootInaccessible is returned when the ROOT ITSELF cannot be opened — it was deleted or
// renamed, its permissions changed, or the name is not a directory. It is deliberately NOT
// ErrPathEscape: nothing escaped anything, and the caller's path may be perfectly fine, so
// reporting it as an escape tells the operator (and the model) to fix an argument that is not
// the problem and hides the one thing that is. Callers that distinguish the two match this
// first and render the root's own words; callers that only print the error say the true thing
// either way.
var ErrRootInaccessible = errors.New("security: workspace root is not accessible")

// ResolveInRoot resolves input (relative to root, or absolute) to a real path and
// confirms it stays within root, following symlinks so an in-workspace symlink to an
// outside target is rejected (a faithful port of the TS oracle's path-safety). A
// not-yet-existing target — the file a write is about to create — is validated against
// its nearest existing ancestor.
//
// It is the single reusable path-safety guard the file tools call (D6): consolidating
// the per-tool copies here means one symlink-aware, traversal-rejecting boundary every
// guarded tool inherits, in every mode.
func ResolveInRoot(input, root string) (string, error) {
	name := OnRootVolume(input, root)
	var resolved string
	if filepath.IsAbs(name) {
		resolved = filepath.Clean(name)
	} else {
		resolved = filepath.Join(root, name)
	}

	realResolved := EvalRealPath(resolved)
	realRoot := EvalRealPath(filepath.Clean(root))

	if realResolved == realRoot {
		return realResolved, nil
	}
	if strings.HasPrefix(realResolved, realRoot+string(filepath.Separator)) {
		return realResolved, nil
	}
	return "", fmt.Errorf("%w: %q", ErrPathEscape, input)
}

// ResolveUnfenced resolves input (relative to root, or absolute) to a real path exactly as
// ResolveInRoot does — the same volume anchoring, the same join, every symlink followed, a
// not-yet-existing path resolved through its nearest existing ancestor — but with no containment
// check: the result may lie anywhere. It is the resolution for a path that no fence binds, an
// exec tool's `workdir` on a call that runs unconfined (ADR 0114), and never a substitute for
// ResolveInRoot where a fence applies.
func ResolveUnfenced(input, root string) string {
	name := OnRootVolume(input, root)
	if filepath.IsAbs(name) {
		return EvalRealPath(filepath.Clean(name))
	}
	return EvalRealPath(filepath.Join(root, name))
}

// OnRootVolume returns input anchored on root's volume when input is rooted but names no volume:
// `\x` or `/x` on Windows, which filepath.IsAbs reports as relative, so a plain Join would land
// it INSIDE root (`C:\ws\x`) rather than at the `C:\x` the caller named. Such an input becomes
// root's volume followed by the cleaned input, and the containment check that follows judges the
// place the path really denotes — outside the workspace, as the same path is on POSIX. Every
// other input comes back unchanged: an absolute path, a relative one, a drive-relative `C:x`, and
// on POSIX (where every rooted path is already absolute) every input.
//
// Every gate that branches on filepath.IsAbs for a model-supplied path passes the path through
// here first, so the write classifier, the write permit and the fence resolve one argument to one
// name.
func OnRootVolume(input, root string) string {
	if input == "" || filepath.IsAbs(input) || filepath.VolumeName(input) != "" || !os.IsPathSeparator(input[0]) {
		return input
	}
	return filepath.VolumeName(root) + filepath.Clean(input)
}

// WorkspaceRelative renders an already-resolved absolute path in its workspace-relative
// form — the short name a caller both DISPLAYS and OPENS the file by. It measures against the
// SYMLINK-RESOLVED root because ResolveInRoot returns a real path: on a box where the root is
// reached through a symlink (macOS /tmp) a plain Rel against the configured root would answer
// with a "../.."-laden path. Anything that still will not relativise falls back to the
// absolute path, which is longer but never wrong — and which a fenced open (SafeOpen and its
// siblings) then accepts only if it is genuinely inside the root, the safe direction.
func WorkspaceRelative(path, root string) string {
	rel, err := filepath.Rel(EvalRealPath(filepath.Clean(root)), path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return path
	}
	return rel
}

// EvalRealPath returns p with every link resolved, never failing: a symlink and, on Windows, a
// junction are both crossed, and a path that does not exist yet resolves through its nearest
// existing ancestor. It is realpath.ResolveLenient under the name this package's callers know;
// both sides of a containment comparison must come from it, so they share one spelling.
func EvalRealPath(p string) string {
	return realpath.ResolveLenient(p)
}
