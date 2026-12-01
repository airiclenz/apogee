package tools

import (
	"path/filepath"
	"strings"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/security"
)

// ----------------------------------------------------------------------------
// The workspaceScopedWriter marker (confinement-execution-contract §3)
// ----------------------------------------------------------------------------
//
// workspaceScopedWriter is the unexported marker carried ONLY by Apogee's own write
// tools. Its unexported method means no type outside this package — and no third-party
// tool in another module (Go's internal/ rule) — can satisfy it, so the dispatch
// disposition may trust it as "Apogee's own path-safety-bounded write" (ADR 0012 D1).
// Such a tool needs no OS confinement: the same trusted boundary that auto-approves it
// in Allow-Edits is what bounds it in Auto.
//
// It rides the tool VALUE (a method set), so it survives registry.Subset for free — a
// sub-agent one level down inherits it with no threading (contract §3.4).
type workspaceScopedWriter interface {
	domain.Tool

	// workspaceWriteTarget resolves the absolute path this call would write, so dispatch
	// can classify in- vs out-of-workspace before Execute (contract §4). ok is false when
	// the call writes nothing inspectable (then dispatch treats it as in-bounds). It
	// performs no write — pure path resolution, reusing the path-safety resolver's logic
	// WITHOUT enforcing containment, so an out-of-workspace target resolves rather than
	// erroring (that classification is what dispatch needs).
	workspaceWriteTarget(call domain.ToolCall) (target writeTarget, ok bool)
}

// writeTarget is one call's write destination in the two spellings the security surfaces
// need, produced together because only the resolver sees both: Named is the absolute path
// the model's own argument NAMES (root-joined and cleaned, nothing followed), Real is that
// path with every symlink resolved — where the write is classified to land.
//
// They differ whenever the argument travels through something that is not the directory it
// appears to be — but not every difference is the operator's business. A workspace ROOT that is
// itself reached through a symlink (macOS /tmp → /private/tmp, a `cd` through a link) puts a
// difference between Named and Real on every path under it, and that difference says nothing
// about the call: the argument went exactly where every other argument goes. The disclosure is
// therefore about the argument's OWN travel: expected is the argument spelled under the root's
// real path, and redirected (write_target.go) compares Real against it, so the root's own link
// is folded out and only a symlink the argument's path passes through of its own — a `docs/`
// that is a link out of the workspace — is named. That fact is the one the operator is otherwise
// never told: the pane, the tool card and the write's own result all quote the argument, so such
// a `docs/` reads as an in-workspace write right up to the moment it lands elsewhere. Keeping the
// spellings on one value is what lets the disclosure be the SAME resolution the gate decided
// from (ResolvedWriteTarget), rather than a second opinion computed on the display side.
//
// Beyond the spellings the value carries the argument it was resolved FROM and the scope it
// was resolved UNDER (write_target.go): a write tool asks its writeScope once per call and then
// reads, stats, discloses and writes through the value, so the verb's every reach for its path is
// the one resolution dispatch classified. The marker's own root-only resolution
// (resolveTargetUnbounded) fills only Named, Real and expected; that is all classification and
// disclosure read. The undo journal and the lexical fences keep receiving Named: they relativise
// against the CONFIGURED root, and a resolved spelling would read as an escape on a host whose
// root is a link (journalTarget).
type writeTarget struct {
	Named string
	Real  string

	// expected is the argument's path spelled under the root's REAL path — what Real is when the
	// argument itself travels through no link — for an argument lexically under the root, and
	// Named itself otherwise (an absolute argument outside the root), so those keep today's
	// comparison. Unexported: it exists only to be compared against Real (redirected).
	expected string

	// input is the argument as the model spelled it — what the fenced primitives take, and what a
	// refusal quotes back.
	input string
	// scope is the execution the value was resolved for: its Fence (root and permit) and journal.
	scope writeScope
}

// IsWorkspaceScopedWriter reports whether t is one of Apogee's own workspace-scoped
// write tools — the signal dispatch keys on to auto-approve an in-workspace write in
// Allow-Edits/Auto with no OS confinement and no Approval (ADR 0012 D1/D5).
func IsWorkspaceScopedWriter(t domain.Tool) bool {
	_, ok := t.(workspaceScopedWriter)
	return ok
}

// WorkspaceWriteTarget exposes the marker's target-path resolution to dispatch without
// exporting the marker interface itself. Returns ("", false) for any tool that is not a
// workspace-scoped writer (or a writer whose call has no inspectable target).
func WorkspaceWriteTarget(t domain.Tool, call domain.ToolCall) (string, bool) {
	target, ok := writeTargetOf(t, call)
	if !ok {
		return "", false
	}
	return target.Real, true
}

// ResolvedWriteTarget is the DISCLOSURE half of the same seam: the absolute path this call's
// write really lands on, returned ONLY when the argument's own path went somewhere else
// (writeTarget.redirected), and "" whenever it did not or the tool writes nothing inspectable.
// Empty therefore means "the argument names its own target" — the ordinary case, a workspace
// root that is itself a symlink included — so a surface that renders this unconditionally says
// nothing extra about an ordinary write and names the redirection on the one that is not (the
// `→ resolves to …` line the approval pane, the tool card and the write's result string share).
//
// It is deliberately the SAME resolution WorkspaceWriteTarget hands dispatch, symlinked final
// name included. That makes the surfaces agree with the gate by construction: the operator is
// shown the very path the blast-radius classification judged, never a second reading of the
// same call. Where the two could be read apart — a final name that is itself a symlink, which
// Fence.WriteFile REPLACES rather than follows — this errs towards disclosing more than the
// write will touch, which is the safe direction for a security surface and the one the gate
// already took.
func ResolvedWriteTarget(t domain.Tool, call domain.ToolCall) string {
	target, ok := writeTargetOf(t, call)
	if !ok || !target.redirected() {
		return ""
	}
	return target.Real
}

// resolvedTargetNote is the RESULT-STRING half of the same disclosure: the tail a tool appends
// to the sentence it reports, naming the path the call really touched when that is not the one
// the argument named. A write tool says where the write landed; read_file says where the bytes
// came from — a read FOLLOWS the link rather than replacing its final name, so for a reader this
// tail is the only place the redirection is said out loud. It is "" for an ordinary call, so a
// result the model reads — and the transcript prints — grows nothing on the common path.
//
// A tool holds its root and its own decoded argument, so this takes the two directly rather than
// re-deriving them through the marker — which a reader does not carry at all: same resolution,
// one less round trip through the call's JSON. The sentence a surface renders is its own (the
// pane and the card share the TUI's); what all three must not do is disagree about the path,
// which is why they all read resolveTargetUnbounded. The tail itself is writeTarget.note's; this
// is the root-only spelling of it for a reader, which holds no writeTarget — every writer now
// reads the tail off its value.
func resolvedTargetNote(input, root string) string {
	target, err := writeScope{fence: security.WorkspaceFence(root)}.target(input)
	if err != nil {
		return ""
	}
	return target.note()
}

// writeTargetOf is the marker lookup both accessors above share: it resolves through the
// unexported seam without exporting the marker interface itself, and yields ok=false for any
// tool that is not a workspace-scoped writer (or a writer whose call has no inspectable
// target).
func writeTargetOf(t domain.Tool, call domain.ToolCall) (writeTarget, bool) {
	w, ok := t.(workspaceScopedWriter)
	if !ok {
		return writeTarget{}, false
	}
	return w.workspaceWriteTarget(call)
}

// pathArgWriteTarget is the shared body of every workspaceScopedWriter's
// workspaceWriteTarget: decode the call's "path" argument and resolve it against root
// WITHOUT the containment check, because dispatch needs an out-of-workspace target to
// resolve rather than error (contract §3). It decodes into a minimal one-field struct
// rather than each tool's args type — every write tool spells the argument "path", which
// two tests keep true from the tools' own surfaces rather than from a literal:
// TestWriteToolsDeclarePathArgument pins each writer's declared schema and args struct to
// that key, and TestWriteTargetsAgreeOnPath drives this body with calls marshalled from
// those very structs, so a rename on either side fails before it can blind the fence.
// Ignoring the rest of the call's arguments is deliberate: classification asks only where
// the write would land, so a malformed sibling argument still yields a target for dispatch
// to judge, and Execute is where that argument is decoded properly and rejected.
//
// It answers off the VALUE Execute will go through (writeScope.target, write_target.go) rather
// than off the bare resolver, so the two can never be two resolutions of one argument; the scope
// is root-only here because classification carries no execution context and needs none — a
// permit changes where a write may land, never where the argument resolves.
func pathArgWriteTarget(call domain.ToolCall, root string) (writeTarget, bool) {
	var args struct {
		Path string `json:"path"`
	}
	if err := decodeArgs(call.Arguments, &args); err != nil {
		return writeTarget{}, false
	}
	target, err := writeScope{fence: security.WorkspaceFence(root)}.target(args.Path)
	if err != nil {
		return writeTarget{}, false
	}
	return target, true
}

// destinationArgWriteTarget is pathArgWriteTarget's twin for the two-path writers (copy_file,
// move_file): what they WRITE is the destination, so that — not the source — is the target
// dispatch classifies. The source is left out deliberately rather than forgotten: it is read
// (or, for a move, removed) through the same os.Root-pinned fence at operation time, which
// refuses an out-of-workspace source outright, so there is no reachable call in which the source
// lands outside the blast radius the destination already described.
//
// Like pathArgWriteTarget it decodes a minimal one-field struct rather than fileOpsArgs, and for
// the same reason: classification asks only where the write would land, so a malformed sibling
// argument still yields a target for dispatch to judge. TestWriteToolsDeclarePathArgument and
// TestWriteTargetsAgreeOnPath drive both bodies from the tools' own surfaces, so a renamed json
// tag fails there instead of blinding the fence. And like it, the answer comes off the VALUE
// Execute resolves the destination through (writeScope.target), root-only for the same reason.
func destinationArgWriteTarget(call domain.ToolCall, root string) (writeTarget, bool) {
	var args struct {
		Destination string `json:"destination"`
	}
	if err := decodeArgs(call.Arguments, &args); err != nil {
		return writeTarget{}, false
	}
	target, err := writeScope{fence: security.WorkspaceFence(root)}.target(args.Destination)
	if err != nil {
		return writeTarget{}, false
	}
	return target, true
}

// resolveTargetUnbounded resolves input (relative to root, or absolute) to an absolute
// real path WITHOUT the containment check ResolveInRoot enforces — the path-resolution
// half of the path-safety logic, used only to classify a write target as in- or
// out-of-workspace. An empty input yields ok=false (nothing inspectable to classify).
//
// It returns the path in both spellings (writeTarget): the root-joined name the argument
// asked for, and that name resolved — plus the spelling the resolved name is EXPECTED to have
// when the argument travels through no link of its own, which is the root's real path with the
// argument's root-relative remainder joined on. This is the ONE place that sees the three, which
// is why the disclosure is derived here rather than recomputed by each surface that renders it.
// An argument that is not lexically under the root (an absolute path elsewhere) has no
// remainder to re-spell, and its expected is Named: the comparison is then the plain one.
func resolveTargetUnbounded(input, root string) (writeTarget, bool) {
	if input == "" {
		return writeTarget{}, false
	}
	input = security.OnRootVolume(input, root)
	named := filepath.Clean(input)
	if !filepath.IsAbs(input) {
		named = filepath.Join(root, input)
	}
	return writeTarget{Named: named, Real: security.EvalRealPath(named), expected: expectedTarget(named, root)}, true
}

// expectedTarget is the spelling named resolves to when nothing under the root redirects it: the
// root's own real path with named's root-relative remainder joined on. named is returned
// unchanged when it is not lexically under the cleaned root, so an argument outside the
// workspace is compared as it is named.
func expectedTarget(named, root string) string {
	cleanRoot := filepath.Clean(root)
	rel, err := filepath.Rel(cleanRoot, named)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return named
	}
	return filepath.Join(security.EvalRealPath(cleanRoot), rel)
}
