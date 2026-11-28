package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Git-aware file operations (2026-08-22) — the shared best-effort index update
//
// move_file and delete_file reproduce the index half of `git mv` / `git rm` automatically: when
// the workspace is a git worktree and the file the call names is TRACKED, the tool stages the
// rename (or the deletion) after the filesystem operation has already succeeded. A model —
// especially a small one — gets rename tracking for free, with no prompting and no second tool
// call; an untracked file or a workspace that is no repository at all leaves the tool's behaviour
// byte-identical to what it was before.
//
// Two rules make that safe to do unconditionally. Staging is BEST-EFFORT: the file operation has
// already happened by the time this runs, so nothing here may turn a completed operation into a
// failed call — every refusal, every absent git, every non-zero git exit returns a note (or
// nothing) rather than an error. And staging is DISCLOSED: a successful stage appends the
// caller's own wording to the tool result, so the model reads that the index changed rather than
// discovering it later through git_status.
//
// Confinement (2026-08-26). This is the one in-process tool path that spawns a subprocess of
// apogee's own, so in Auto with confine-to-workspace the Run verdict carries the Confinement
// handle (internal/agent's confineChildren) and gitWrite — the one write call the git tools spawn
// through — fences the git child in the very box a git TOOL's child would have run in. On every other rung the child's bound is its HARDENED ARGV
// instead — apogee's own fixed `git add -A -- :(literal)<path>`, with the repository's own
// command-valued config refused — which is the blast radius a workspace-scoped write already
// declares. Best-effort survives a box that cannot be established: ErrConfinementUnavailable
// reaches the staging `add` as a Go error and is reported as a "(git staging skipped: …)" note,
// and at the trackedness probe it joins the silent skips. Neither is a demote and neither fails
// the call — the file operation has already happened.
//
// Undo interplay (ADR 0051, ratified 2026-08-22 as accept-and-document). /undo restores WORKTREE
// bytes from the per-exchange pre-image journal and deliberately does not touch the index. After
// undoing a staged rename or deletion the staged entry therefore remains — visible in
// git_status, harmless, and resolved by a later `git add -A` or `git restore --staged <path>`.
// Extending the journal to revert index operations is deliberately out of scope: the journal's
// contract is bytes, and an undo that silently rewrote the index would be the surprising half.

// stageGitPaths stages paths in the workspace's git index after a file operation has already
// succeeded, and returns the note the caller should append to its result text: successNote when
// the stage happened, " (git staging skipped: <reason>)" when git was reachable but the staging
// itself failed, and "" when there was nothing to stage.
//
// paths[0] is by contract the PRE-operation source path — the path whose trackedness decides
// whether anything is staged at all. The probe reads the INDEX (`git ls-files --error-unmatch`),
// so running it after the rename or the unlink still sees that old path; one probe therefore
// covers both "this is not a repository" and "the source was never tracked", which are the two
// cases that must leave the index alone. The remaining paths are the operation's other side (a
// rename's destination, an overwritten destination's replacement) and are staged with the same
// pathspec pair.
//
// Every pathspec carries the :(literal) magic, so a file whose name contains *, ? or [ is staged
// as the file it is rather than glob-interpreted. Paths are passed exactly as the tool received
// them: gitWrite runs with the workspace root as cwd and git resolves relative and
// absolute-inside-repo pathspecs from there, so a workspace that is a SUBDIRECTORY of the
// repository needs no special handling.
//
// h is the calling tool's execHost: its look resolves the staging git and its run launches it,
// so the staging git is the git that tool's host answers (a fake in a test, the real operating
// system in production).
func stageGitPaths(ctx context.Context, root string, h execHost, successNote string, paths ...string) string {
	if len(paths) == 0 {
		return ""
	}

	// A missing git, the exec fence's refusal and a probe that answers "not tracked" (or cannot
	// answer) are all silent skips: staging is a courtesy on top of an operation that already
	// stands, and none of them is something the model can act on. gitWrite folds the first two
	// into the same ok=false as the probe's own non-zero exit.
	_, _, ok, err := gitWrite(ctx, root, h, "ls-files", []string{"--error-unmatch", "--", literalPathspec(paths[0])}, "")
	if err != nil || !ok {
		return ""
	}

	args := make([]string, 0, 2+len(paths))
	args = append(args, "-A", "--")
	for _, path := range paths {
		args = append(args, literalPathspec(path))
	}
	// A Go error here is a cancelled context or a confinement-unavailable demotion (the runGit
	// contract) rather than git's own verdict; it is still a stage that did not happen, and the
	// model is told the same way. An add the backstop or the cancellation killed may have left
	// git's index lock behind, so those two notes name it when it is there.
	add, _, ok, err := gitWrite(ctx, root, h, "add", args, "")
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return stagingInterrupted(root, err.Error())
		}
		return stagingSkipped(err.Error())
	}
	if add.TimedOut {
		return stagingInterrupted(root, "git add timed out after "+gitToolBackstop.String())
	}
	if !ok {
		return stagingSkipped(add.CombinedOutput)
	}
	return successNote
}

// stagingSkipped renders a failed stage as the note appended to an otherwise successful result.
// It keeps the FIRST line of what git said: git's own first line names the problem, and the tail
// is advice aimed at a human at a terminal.
func stagingSkipped(reason string) string {
	return " (git staging skipped: " + firstReasonLine(reason) + ")"
}

// stagingInterrupted is stagingSkipped for an add that was killed — by gitToolBackstop or by a
// cancellation — rather than one git itself refused. A killed git can leave its index lock
// behind, and every later git call in the repository then fails until someone removes it, so
// the note names the lock when it exists afterwards. apogee never deletes it: another git may
// still hold it, and only the operator can tell.
func stagingInterrupted(root, reason string) string {
	clause := firstReasonLine(reason)
	if lock, ok := staleIndexLock(root); ok {
		clause += "; " + lock + " was left behind — remove it once no git process is running"
	}
	return " (git staging skipped: " + clause + ")"
}

// firstReasonLine is the first non-blank line of reason, or "git add failed" when it has none.
func firstReasonLine(reason string) string {
	first := strings.TrimSpace(reason)
	if cut := strings.IndexAny(first, "\r\n"); cut >= 0 {
		first = strings.TrimSpace(first[:cut])
	}
	if first == "" {
		first = "git add failed"
	}
	return first
}

// staleIndexLock reports the index lock of the repository holding root, named relative to root,
// when that file exists. The repository is the nearest directory at or above root that holds a
// .git entry — a workspace may be a subdirectory of its repository. Where that .git is a file
// (a linked worktree or a submodule, whose real git directory lives elsewhere) there is no lock
// to name here, and ok is false.
func staleIndexLock(root string) (string, bool) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", false
	}
	for dir := absRoot; ; {
		gitDir := filepath.Join(dir, ".git")
		if info, err := os.Stat(gitDir); err == nil {
			if !info.IsDir() {
				return "", false
			}
			lock := filepath.Join(gitDir, "index.lock")
			if _, err := os.Stat(lock); err != nil {
				return "", false
			}
			rel, err := filepath.Rel(absRoot, lock)
			if err != nil {
				return lock, true
			}
			return filepath.ToSlash(rel), true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}
