package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/security"
)

// WriteFileToolName is the published name of the write_file tool. It is exported for the one
// reader outside this package that must name the tool rather than hold it: the engine's step-cap
// wrap-up, which keeps exactly this tool on the menu for a delegation's `output_path`
// (SubAgentArgs.OutputPath).
const WriteFileToolName = "write_file"

// overCapJournalNote is the tail write_file's result carries when the file it overwrote was over
// security.SafeReadFileCapped's bound under a recording journal: the capped capture kept no copy
// (writeTarget.writeCapped). The workspace snapshot leaves out a file over the same bound
// (snapshot.Store.Capture), so the sentence stays true whether or not workspace snapshots run.
const overCapJournalNote = "; the previous content is over 64 MiB, so neither the write journal nor the workspace snapshot kept a copy of it — /undo cannot restore it"

var writeFileSpec = toolSpec{
	name:        WriteFileToolName,
	description: "Create or overwrite a file with the given content. Parent directories are created as needed.",
	schema: json.RawMessage(`{
  "type": "object",
  "required": ["path", "content"],
  "properties": {
    "path": {"type": "string", "description": "File path to write, relative to the workspace root or absolute"},
    "content": {"type": "string", "description": "The full content to write to the file"}
  }
}`),
}

type writeFileArgs struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// WriteFile creates or overwrites a file with the given content, creating parent
// directories as needed. It is a write tool — the loop routes it through Approval in
// Ask-Before before Execute is called (P1.2).
type WriteFile struct {
	toolSpec
	root   string
	marker markerGuard // refuses a write of "[redacted]" over a secret the file holds; nil checks nothing
}

// NewWriteFile returns a write_file tool that resolves paths within root.
func NewWriteFile(root string) *WriteFile { return &WriteFile{toolSpec: writeFileSpec, root: root} }

// ReadOnly reports that write_file is write-capable — it returns false, the signal
// that the loop must gate it through Approval in Ask-Before (domain.ReadOnlyTool).
func (t *WriteFile) ReadOnly() bool { return false }

// ArgRoles declares `content` — the body written — as payload (domain.ArgRolePayload): text
// the tool stores, not an action, so a document that merely names a guarded path is not
// judged by what it mentions. The target `path` stays fully inspected.
func (t *WriteFile) ArgRoles() map[string]domain.ArgRole {
	return map[string]domain.ArgRole{"content": domain.ArgRolePayload}
}

// workspaceWriteTarget resolves the absolute path this call would write so dispatch can
// classify in- vs out-of-workspace before Execute (the workspaceScopedWriter marker,
// confinement-execution-contract §3). It performs no write — pure path resolution using
// the same root the Execute path resolves against, WITHOUT the containment check, so an
// out-of-workspace target resolves rather than erroring (that is the classification
// dispatch needs). A call with no decodable path yields ok=false (treated as in-bounds).
// This method being unexported is what makes write_file an Apogee-own writer no
// third-party tool can fake (contract §3.2) — the method stays per-type even though
// every writer shares one body (pathArgWriteTarget), because the marker IS the method set.
func (t *WriteFile) workspaceWriteTarget(call domain.ToolCall) (writeTarget, bool) {
	return pathArgWriteTarget(call, t.root)
}

// Execute writes content to the file named in call.Arguments, honouring ctx
// cancellation. Bad arguments, oversized content, or a path that escapes the root are
// reported as IsError results; the write itself is atomic to the model's view (it
// either fully succeeds or the result is an error).
//
// The result carries the Edit regions of what the write CHANGED as its domain.ToolSummary
// (okEditRegions, regions.go), cut from the file as it was read against the content as written —
// so an overwrite reports the lines that differ rather than the whole file, and a host paints the
// Split diff from the same structured half the edit tools hand it (ADR 0052). A create, and any
// original the pre-read could not reach, records the whole content as one inserted region
// (okInsertedRegion); content identical to what is already there records no region and the result
// carries no summary at all. The prose sentence the model reads is the same either way.
//
// The existing file is read at most up to security.SafeReadFileCapped's 64 MiB bound, for the diff
// and for the undo pre-image alike (writeTarget.writeCapped): an original over it still gets
// overwritten, diffs as one inserted region, journals nothing, and — when a journal is recording —
// the sentence says /undo has no copy of it (overCapJournalNote).
func (t *WriteFile) Execute(ctx context.Context, call domain.ToolCall) (domain.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return domain.ToolResult{}, err
	}

	args, fail, ok := decodeToolArgs[writeFileArgs](call)
	if !ok {
		return fail, nil
	}

	// The one resolution of this call's path (writeScope.target): every reach below — the
	// pre-flight stat, the pre-read, the disclosure and the write — goes through this value, so
	// they describe the same file as the one dispatch classified. An empty path is its refusal.
	target, err := writeScopeOf(ctx, t.root).target(args.Path)
	if err != nil {
		return errorResult(call.ID, err.Error()), nil
	}
	if len(args.Content) > maxFileContentBytes {
		return errorResult(call.ID, fmt.Sprintf("content too large: %d bytes (max %d)", len(args.Content), maxFileContentBytes)), nil
	}

	// A directory at the target is refused in words before the write can fail in the fence's:
	// the write renames a staged file over the name, and the "file exists" that answers a
	// directory there says nothing a model can act on. The stat looks where the write itself will
	// look (writeTarget.stat: the workspace fence, or an approved escape's permitted target), as
	// checkFileOpsDestination does; every other stat outcome is left to the write to decide.
	if info, err := target.stat(); err == nil && info.IsDir() {
		return errorResult(call.ID, "write_file: target is a directory: "+args.Path), nil
	}

	// The file as it stands, read through the fence the write itself uses, so the result can
	// carry the Edit regions of what this call actually changed (ADR 0052) rather than only the
	// content the request already stated. A read that fails for ANY reason degrades to an EMPTY
	// before side — the ordinary create, where nothing is there yet, and the rare unreadable
	// original alike: a tool that read nothing at all until today must not start refusing writes
	// on a read error. The read is capped: an original over the bound is not read into memory for
	// a diff it would only feed, and its ErrTooLarge is what tells this call the capped capture
	// below kept no pre-image.
	original, readErr := target.readCapped()
	journalNote := ""
	if errors.Is(readErr, security.ErrTooLarge) && target.scope.journal != nil {
		journalNote = overCapJournalNote
	}

	// Where this write REALLY lands, read before the write rather than after it, so the
	// sentence below says the same thing the approval pane said about the same call — after
	// the write the final name is a plain file whatever it was, and the two surfaces would
	// part company on exactly the call worth disclosing (writeTarget.note).
	resolved := target.note()

	// A write that would put the redaction marker over a secret the file holds is refused before
	// anything lands (markerGuard): the model saw "[redacted]" where that value stands.
	if t.marker.refuses(string(original), args.Content) {
		return errorResult(call.ID, markerWriteRefusal), nil
	}

	// TOCTOU-safe write: the workspace fence is enforced AT WRITE TIME through an
	// os.Root pinned at t.root, so a path component swapped to an outside-pointing
	// symlink — including a concurrent swap by a confined subprocess — is refused
	// rather than followed (security review H1). Parent directories are created within
	// the same fence.
	if err := target.writeCapped([]byte(args.Content), 0o644); err != nil {
		return errorResult(call.ID, err.Error()), nil
	}

	content := fmt.Sprintf("wrote %d bytes to %s%s%s", len(args.Content), args.Path, resolved, journalNote) +
		syntaxTrailer(args.Path, args.Content)
	if readErr != nil {
		return okInsertedRegion(call.ID, content, args.Content), nil
	}
	return okEditRegions(call.ID, content, string(original), args.Content), nil
}

var (
	_ domain.Tool           = (*WriteFile)(nil)
	_ workspaceScopedWriter = (*WriteFile)(nil)
)
