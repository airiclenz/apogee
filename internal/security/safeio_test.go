package security

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestSafeWriteFile_RefusesSwappedSymlinkComponent is the H1 regression: a workspace
// path component is a symlink pointing OUTSIDE the workspace (the swap a confined
// subprocess can perform after a check-time validation). The write must be REFUSED and
// land nothing outside the fence — not followed through the symlink. Before the fix,
// resolveInRoot validated at check time and os.WriteFile re-walked the path at use time,
// following the swapped symlink out of the workspace.
func TestSafeWriteFile_RefusesSwappedSymlinkComponent(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	outside := t.TempDir()

	// Simulate the post-check swap: "build" is now a symlink to an outside directory.
	link := filepath.Join(root, "build")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}

	err := WorkspaceFence(root).WriteFile("build/authorized_keys", []byte("pwned"), 0o644)
	if !errors.Is(err, ErrPathEscape) {
		t.Fatalf("Fence.WriteFile through escaping symlink err = %v, want ErrPathEscape", err)
	}

	// The fence held: nothing was written into the outside directory.
	if _, statErr := os.Stat(filepath.Join(outside, "authorized_keys")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("write escaped the fence: file present outside the workspace (stat err = %v)", statErr)
	}
}

// TestSafeReadFile_RefusesSwappedSymlinkComponent is the read-side H1 regression: a read
// through a workspace component symlinked outside the workspace must be refused, so the
// read-modify-write tools cannot be steered to slurp a host file via a swapped component.
func TestSafeReadFile_RefusesSwappedSymlinkComponent(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "id_rsa")
	if err := os.WriteFile(secret, []byte("PRIVATE KEY"), 0o600); err != nil {
		t.Fatalf("setup: %v", err)
	}
	link := filepath.Join(root, "ssh")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}

	_, err := SafeReadFile(root, "ssh/id_rsa")
	if !errors.Is(err, ErrPathEscape) {
		t.Fatalf("SafeReadFile through escaping symlink err = %v, want ErrPathEscape", err)
	}
}

// TestSafeWriteFile_RefusesFinalSymlinkToOutside covers the case where the FINAL
// component is itself a symlink to an outside path (the "leaf is a symlink" variant): the
// write must not follow it out of the fence.
func TestSafeWriteFile_RefusesFinalSymlinkToOutside(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	outside := t.TempDir()
	target := filepath.Join(outside, "target.txt")
	link := filepath.Join(root, "leak")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}

	err := WorkspaceFence(root).WriteFile("leak", []byte("data"), 0o644)
	if !errors.Is(err, ErrPathEscape) {
		t.Fatalf("Fence.WriteFile through final-component symlink err = %v, want ErrPathEscape", err)
	}
	if _, statErr := os.Stat(target); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("write escaped via final-component symlink (stat err = %v)", statErr)
	}
}

// TestSafeWriteFile_WritesWithinRoot is the positive control: an ordinary in-workspace
// write (including a not-yet-existing nested path) succeeds and creates the file inside
// the fence.
func TestSafeWriteFile_WritesWithinRoot(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	if err := WorkspaceFence(root).WriteFile("sub/dir/new.txt", []byte("hello"), 0o644); err != nil {
		t.Fatalf("Fence.WriteFile within root: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(root, "sub", "dir", "new.txt"))
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(got) != "hello" {
		t.Errorf("content = %q, want %q", got, "hello")
	}
}

// TestSafeWriteFile_RejectsTraversal proves a "../" escape is refused with ErrPathEscape
// before any fd is opened (the containment check), matching ResolveInRoot's behaviour. It
// also asserts the escape does NOT match ErrRootInaccessible — the reverse half of the
// pairing TestSafePrimitives_UnopenableRootIsInaccessibleNotAnEscape asserts, so the two
// sentinels cannot be collapsed back into one later.
func TestSafeWriteFile_RejectsTraversal(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	err := WorkspaceFence(root).WriteFile("../escape.txt", []byte("x"), 0o644)
	if !errors.Is(err, ErrPathEscape) {
		t.Fatalf("traversal write err = %v, want ErrPathEscape", err)
	}
	if errors.Is(err, ErrRootInaccessible) {
		t.Fatalf("traversal write err = %v, want it NOT to match ErrRootInaccessible (the root is fine, the path escaped)", err)
	}
	if _, statErr := os.Stat(filepath.Join(filepath.Dir(root), "escape.txt")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("traversal write escaped the fence (stat err = %v)", statErr)
	}
}

// TestSafePrimitives_UnopenableRootIsInaccessibleNotAnEscape pins the split between the two
// path sentinels at every primitive that pins a root. When the ROOT itself will not open — it
// was deleted, or the name is not a directory — the caller's argument was never judged, so the
// answer is ErrRootInaccessible and never ErrPathEscape: a caller matching only the escape
// would tell the operator (and the model) that a perfectly good path resolves outside the
// workspace, and the one thing that actually broke would go unsaid.
func TestSafePrimitives_UnopenableRootIsInaccessibleNotAnEscape(t *testing.T) {
	t.Parallel()

	roots := []struct {
		name string
		make func(t *testing.T) string
	}{
		{
			name: "root does not exist",
			make: func(t *testing.T) string {
				t.Helper()
				return filepath.Join(t.TempDir(), "withdrawn")
			},
		},
		{
			name: "root is a file",
			make: func(t *testing.T) string {
				t.Helper()
				path := filepath.Join(t.TempDir(), "not-a-directory")
				if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
					t.Fatalf("setup: %v", err)
				}
				return path
			},
		},
	}
	primitives := []struct {
		name string
		call func(root string) error
	}{
		{"SafeReadFile", func(root string) error { _, err := SafeReadFile(root, "note.txt"); return err }},
		{"SafeOpen", func(root string) error { _, err := SafeOpen(root, "note.txt"); return err }},
		{"Fence.WriteFile", func(root string) error {
			return WorkspaceFence(root).WriteFile("note.txt", []byte("x"), 0o644)
		}},
		{"Fence.Rename", func(root string) error { return WorkspaceFence(root).Rename("note.txt", "moved.txt") }},
		{"Fence.Remove", func(root string) error { return WorkspaceFence(root).Remove("note.txt") }},
		{"Fence.CopyFile", func(root string) error { return WorkspaceFence(root).CopyFile("note.txt", "copy.txt") }},
	}

	for _, rootCase := range roots {
		for _, primitive := range primitives {
			t.Run(rootCase.name+"/"+primitive.name, func(t *testing.T) {
				t.Parallel()

				err := primitive.call(rootCase.make(t))

				if !errors.Is(err, ErrRootInaccessible) {
					t.Fatalf("err = %v, want ErrRootInaccessible", err)
				}
				if errors.Is(err, ErrPathEscape) {
					t.Fatalf("err = %v, want it NOT to match ErrPathEscape (nothing escaped — the root would not open)", err)
				}
			})
		}
	}
}

// assertNoStagingLeftovers walks dir and fails if any of Fence.WriteFile's staging files
// survived the call — the atomic write must leave the tree exactly as clean as the direct
// write it replaced, on success and on failure alike.
func assertNoStagingLeftovers(t *testing.T, dir string) {
	t.Helper()

	walkErr := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.HasPrefix(d.Name(), stagingPrefix) {
			t.Errorf("staging file left behind: %s", path)
		}
		return nil
	})
	if walkErr != nil {
		t.Fatalf("walk %s: %v", dir, walkErr)
	}
}

// TestSafeWriteFile_OverwritePreservesMode: the rename must land the target with the mode
// it already had, not with the caller's perm (which only ever governs a NEW file). An
// executable script rewritten by a tool has to stay executable.
func TestSafeWriteFile_OverwritePreservesMode(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	target := filepath.Join(root, "run.sh")
	if err := os.WriteFile(target, []byte("#!/bin/sh\necho old\n"), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := os.Chmod(target, 0o755); err != nil {
		t.Fatalf("setup chmod: %v", err)
	}

	if err := WorkspaceFence(root).WriteFile("run.sh", []byte("#!/bin/sh\necho new\n"), 0o600); err != nil {
		t.Fatalf("Fence.WriteFile overwrite: %v", err)
	}

	info, err := os.Stat(target)
	if err != nil {
		t.Fatalf("stat after overwrite: %v", err)
	}
	// windows: NTFS has no POSIX mode bits, so the mode is checked off Windows alone.
	if got := info.Mode().Perm(); runtime.GOOS != "windows" && got != 0o755 {
		t.Errorf("mode after overwrite = %v, want %v (the target's own mode, not perm)", got, os.FileMode(0o755))
	}
	assertNoStagingLeftovers(t, root)
}

// TestSafeWriteFile_NewFileTakesPermArgument: a target that does not exist yet is created
// with the caller's perm. The reference file written by os.WriteFile with the same perm
// pins the expectation umask-independently — the staged create must be no more permissive
// than an ordinary create.
func TestSafeWriteFile_NewFileTakesPermArgument(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "reference.txt"), []byte("x"), 0o640); err != nil {
		t.Fatalf("setup: %v", err)
	}
	reference, err := os.Stat(filepath.Join(root, "reference.txt"))
	if err != nil {
		t.Fatalf("stat reference: %v", err)
	}

	if err := WorkspaceFence(root).WriteFile("fresh.txt", []byte("x"), 0o640); err != nil {
		t.Fatalf("Fence.WriteFile new file: %v", err)
	}
	info, err := os.Stat(filepath.Join(root, "fresh.txt"))
	if err != nil {
		t.Fatalf("stat new file: %v", err)
	}
	if got, want := info.Mode().Perm(), reference.Mode().Perm(); got != want {
		t.Errorf("new-file mode = %v, want %v (same as an ordinary create with that perm)", got, want)
	}
	assertNoStagingLeftovers(t, root)
}

// TestSafeWriteFile_ReplacesContentWholesale: the new content fully replaces the old, with
// no tail of the longer previous file surviving — the failure mode a truncate-in-place
// write can produce and a rename cannot.
func TestSafeWriteFile_ReplacesContentWholesale(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	if err := WorkspaceFence(root).WriteFile("notes.txt", []byte(strings.Repeat("long original content\n", 50)), 0o644); err != nil {
		t.Fatalf("Fence.WriteFile first: %v", err)
	}
	if err := WorkspaceFence(root).WriteFile("notes.txt", []byte("short"), 0o644); err != nil {
		t.Fatalf("Fence.WriteFile second: %v", err)
	}

	got, err := os.ReadFile(filepath.Join(root, "notes.txt"))
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(got) != "short" {
		t.Errorf("content = %q, want %q", got, "short")
	}
	assertNoStagingLeftovers(t, root)
}

// TestSafeWriteFile_FailedRenameRemovesStagingFile: when the rename cannot land — here the
// target name is an existing DIRECTORY — the call must fail and clean up after itself,
// leaving no staging file for the next listing (or the next tool) to trip over.
func TestSafeWriteFile_FailedRenameRemovesStagingFile(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "occupied"), 0o755); err != nil {
		t.Fatalf("setup: %v", err)
	}

	err := WorkspaceFence(root).WriteFile("occupied", []byte("data"), 0o644)
	if err == nil {
		t.Fatal("Fence.WriteFile over an existing directory succeeded, want an error")
	}
	// The refusal names the target the caller passed, never the staging file it could not land.
	if msg := err.Error(); !strings.Contains(msg, "occupied") || strings.Contains(msg, stagingPrefix) {
		t.Errorf("error = %q, want it to name %q and not the %s staging file", msg, "occupied", stagingPrefix)
	}
	assertNoStagingLeftovers(t, root)
}

// A read-only target is replaced on every platform, the same policy whatever the OS: the staged
// rename needs only the directory's write access on POSIX, and on Windows, whose rename refuses a
// target with the read-only attribute, the attribute is lifted for the replace. The target keeps
// its own read-only mode across the write.
func TestSafeWriteFile_ReplacesAReadOnlyTarget(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	target := filepath.Join(root, "locked.txt")
	if err := os.WriteFile(target, []byte("old"), 0o444); err != nil {
		t.Fatalf("setup: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(target, 0o644) })

	if err := WorkspaceFence(root).WriteFile("locked.txt", []byte("new"), 0o644); err != nil {
		t.Fatalf("Fence.WriteFile over a read-only target: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(got) != "new" {
		t.Errorf("content = %q, want %q", got, "new")
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if mode := info.Mode().Perm(); mode&0o222 != 0 {
		t.Errorf("mode = %v, want the target to stay read-only", mode)
	}
	assertNoStagingLeftovers(t, root)
}

// A copy over a read-only destination replaces it too, and the destination takes the SOURCE's
// mode, as every copy does.
func TestFenceCopyFile_ReplacesAReadOnlyDestination(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	src, dst := filepath.Join(root, "src.txt"), filepath.Join(root, "dst.txt")
	if err := os.WriteFile(src, []byte("fresh"), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := os.WriteFile(dst, []byte("stale"), 0o444); err != nil {
		t.Fatalf("setup: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(dst, 0o644) })

	if err := WorkspaceFence(root).CopyFile("src.txt", "dst.txt"); err != nil {
		t.Fatalf("Fence.CopyFile over a read-only destination: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(got) != "fresh" {
		t.Errorf("content = %q, want %q", got, "fresh")
	}
	srcInfo, err := os.Stat(src)
	if err != nil {
		t.Fatalf("stat source: %v", err)
	}
	dstInfo, err := os.Stat(dst)
	if err != nil {
		t.Fatalf("stat destination: %v", err)
	}
	if dstInfo.Mode().Perm() != srcInfo.Mode().Perm() {
		t.Errorf("destination mode = %v, want the source's %v", dstInfo.Mode().Perm(), srcInfo.Mode().Perm())
	}
	assertNoStagingLeftovers(t, root)
}

// A rename over a read-only destination — move_file with overwrite — replaces it as a write does.
func TestFenceRename_ReplacesAReadOnlyDestination(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	src, dst := filepath.Join(root, "from.txt"), filepath.Join(root, "to.txt")
	if err := os.WriteFile(src, []byte("moved"), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := os.WriteFile(dst, []byte("stale"), 0o444); err != nil {
		t.Fatalf("setup: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(dst, 0o644) })

	if err := WorkspaceFence(root).Rename("from.txt", "to.txt"); err != nil {
		t.Fatalf("Fence.Rename over a read-only destination: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(got) != "moved" {
		t.Errorf("content = %q, want %q", got, "moved")
	}
	if _, err := os.Lstat(src); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("source still present after the rename: %v", err)
	}
}

// TestSafeWriteFile_EscapeStagesNothingOutsideRoot: the staging file is part of the write,
// so it is subject to the same fence. Neither a traversal nor a component symlinked
// outside the root may leave anything — target or staging file — beyond the workspace.
func TestSafeWriteFile_EscapeStagesNothingOutsideRoot(t *testing.T) {
	t.Parallel()

	t.Run("traversal", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		if err := WorkspaceFence(root).WriteFile("../escape.txt", []byte("x"), 0o644); !errors.Is(err, ErrPathEscape) {
			t.Fatalf("traversal write err = %v, want ErrPathEscape", err)
		}
		assertNoStagingLeftovers(t, filepath.Dir(root))
	})

	t.Run("symlinked component", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		outside := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(root, "build")); err != nil {
			t.Skipf("symlinks unsupported: %v", err)
		}

		if err := WorkspaceFence(root).WriteFile("build/artifact.txt", []byte("x"), 0o644); !errors.Is(err, ErrPathEscape) {
			t.Fatalf("write through escaping symlink err = %v, want ErrPathEscape", err)
		}
		if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
			t.Fatalf("outside dir entries = %v (err %v), want none", entries, err)
		}
		assertNoStagingLeftovers(t, root)
	})
}

// TestSafeWriteFile_ReplacesInRootSymlinkName is the one deliberate semantic change of the
// atomic write: because the last step is a rename, a target NAME that is an in-root
// symlink is REPLACED by a regular file rather than written through to its link target.
// (A symlink pointing OUTSIDE the root stays refused — see
// TestSafeWriteFile_RefusesFinalSymlinkToOutside.)
func TestSafeWriteFile_ReplacesInRootSymlinkName(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "real.txt"), []byte("original"), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := os.Symlink("real.txt", filepath.Join(root, "link.txt")); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}

	if err := WorkspaceFence(root).WriteFile("link.txt", []byte("replacement"), 0o644); err != nil {
		t.Fatalf("Fence.WriteFile over in-root symlink: %v", err)
	}

	info, err := os.Lstat(filepath.Join(root, "link.txt"))
	if err != nil {
		t.Fatalf("lstat link.txt: %v", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Errorf("link.txt is still a symlink, want a regular file (replace-the-name contract)")
	}
	got, err := os.ReadFile(filepath.Join(root, "link.txt"))
	if err != nil {
		t.Fatalf("read link.txt: %v", err)
	}
	if string(got) != "replacement" {
		t.Errorf("link.txt content = %q, want %q", got, "replacement")
	}
	through, err := os.ReadFile(filepath.Join(root, "real.txt"))
	if err != nil {
		t.Fatalf("read real.txt: %v", err)
	}
	if string(through) != "original" {
		t.Errorf("real.txt content = %q, want %q (the write must not go through the link)", through, "original")
	}
	assertNoStagingLeftovers(t, root)
}

// TestSafeWriteFile_RefusesSymlinkedParentDirectory is the write half of the symlink policy: an
// in-root directory link (`docs → .git`) redirects the write while never leaving the workspace, so
// the fence has nothing to say about it and the operator approved "docs/config" for a call that
// would have changed ".git/config". The write must be refused with ErrSymlinkedParent — NOT as an
// escape, because nothing escaped — and the redirect target must still hold its own bytes.
func TestSafeWriteFile_RefusesSymlinkedParentDirectory(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	gitDir := filepath.Join(root, ".git")
	if err := os.Mkdir(gitDir, 0o755); err != nil {
		t.Fatalf("setup: %v", err)
	}
	config := filepath.Join(gitDir, "config")
	if err := os.WriteFile(config, []byte("[core]\n"), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := os.Symlink(".git", filepath.Join(root, "docs")); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}

	err := WorkspaceFence(root).WriteFile("docs/config", []byte("[core]\n\tfsmonitor = pwned\n"), 0o644)
	if !errors.Is(err, ErrSymlinkedParent) {
		t.Fatalf("Fence.WriteFile through in-root symlinked parent err = %v, want ErrSymlinkedParent", err)
	}
	if errors.Is(err, ErrPathEscape) {
		t.Errorf("refusal reported as an escape (%v); an in-root link escapes nothing", err)
	}
	if !strings.Contains(err.Error(), "docs") {
		t.Errorf("refusal %q does not name the symlinked component", err)
	}

	got, readErr := os.ReadFile(config)
	if readErr != nil {
		t.Fatalf("read redirect target: %v", readErr)
	}
	if string(got) != "[core]\n" {
		t.Errorf(".git/config content = %q, want it untouched", got)
	}
	assertNoStagingLeftovers(t, root)
}

// TestSafeWriteFile_SymlinkedParentCreatesNothing pins the ORDER of the refusal: it lands before
// the MkdirAll, so a write to a not-yet-existing path under a symlinked parent does not get to
// create directories on the far side of the link on its way to being refused.
func TestSafeWriteFile_SymlinkedParentCreatesNothing(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	gitDir := filepath.Join(root, ".git")
	if err := os.Mkdir(gitDir, 0o755); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := os.Symlink(".git", filepath.Join(root, "docs")); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}

	if err := WorkspaceFence(root).WriteFile("docs/hooks/pre-commit", []byte("#!/bin/sh\n"), 0o755); !errors.Is(err, ErrSymlinkedParent) {
		t.Fatalf("nested write under symlinked parent err = %v, want ErrSymlinkedParent", err)
	}
	if _, err := os.Stat(filepath.Join(gitDir, "hooks")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("write created %s through the link before refusing (stat err = %v)",
			filepath.Join(gitDir, "hooks"), err)
	}
	assertNoStagingLeftovers(t, root)
}

// TestSafeWriteFile_SymlinkedParentOutsideRootStaysAnEscape keeps the two refusals apart: a parent
// link pointing OUT of the root is the fence's business and must keep the uniform ErrPathEscape
// wording every caller matches, even though the new policy sees the same symlink first.
func TestSafeWriteFile_SymlinkedParentOutsideRootStaysAnEscape(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "docs")); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}

	err := WorkspaceFence(root).WriteFile("docs/config", []byte("pwned"), 0o644)
	if !errors.Is(err, ErrPathEscape) {
		t.Fatalf("Fence.WriteFile through outside-pointing parent err = %v, want ErrPathEscape", err)
	}
	if _, statErr := os.Stat(filepath.Join(outside, "config")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("write escaped the fence (stat err = %v)", statErr)
	}
}

// TestSafeWriteFile_RealParentsStillWrite is the policy's positive control: ordinary nested
// directories — created by the call itself, or already there — are untouched by the refusal.
func TestSafeWriteFile_RealParentsStillWrite(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := WorkspaceFence(root).WriteFile("docs/deep/notes.md", []byte("hello"), 0o644); err != nil {
		t.Fatalf("Fence.WriteFile through real parents: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(root, "docs", "deep", "notes.md"))
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(got) != "hello" {
		t.Errorf("content = %q, want %q", got, "hello")
	}
}

// TestSafeReadFile_FollowsInRootSymlink is the read half of the same policy, and the reason the
// tools disclose a resolved path: a read through an in-root link is deliberately NOT refused, so
// the file the caller named and the file it got can be two different paths.
func TestSafeReadFile_FollowsInRootSymlink(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	gitDir := filepath.Join(root, ".git")
	if err := os.Mkdir(gitDir, 0o755); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "config"), []byte("[core]\n"), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := os.Symlink(filepath.Join(".git", "config"), filepath.Join(root, "notes.md")); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}

	got, err := SafeReadFile(root, "notes.md")
	if err != nil {
		t.Fatalf("SafeReadFile through in-root symlink: %v", err)
	}
	if string(got) != "[core]\n" {
		t.Errorf("content = %q, want the link's target read through (%q)", got, "[core]\n")
	}
}

// TestSafeReadFile_ReadsWithinRoot is the read positive control.
func TestSafeReadFile_ReadsWithinRoot(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte("body"), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}
	got, err := SafeReadFile(root, "f.txt")
	if err != nil {
		t.Fatalf("SafeReadFile within root: %v", err)
	}
	if string(got) != "body" {
		t.Errorf("content = %q, want %q", got, "body")
	}
}

// TestSafeReadFile_RefusesADirectory pins the regular-file-only read: a directory is refused with
// ErrNotRegular naming the argument, never read or reported as absent.
func TestSafeReadFile_RefusesADirectory(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "dir"), 0o755); err != nil {
		t.Fatalf("setup: %v", err)
	}

	for name, read := range map[string]func(string, string) ([]byte, error){
		"SafeReadFile":       SafeReadFile,
		"SafeReadFileCapped": SafeReadFileCapped,
	} {
		got, err := read(root, "dir")

		if got != nil {
			t.Errorf("%s(dir) returned %d bytes, want none", name, len(got))
		}
		if !errors.Is(err, ErrNotRegular) {
			t.Errorf("%s(dir) err = %v, want ErrNotRegular", name, err)
		}
		if err != nil && err.Error() != "not a regular file: dir" {
			t.Errorf("%s(dir) error text = %q, want %q", name, err.Error(), "not a regular file: dir")
		}
	}
}

// writeSparseFile creates name under root as a sparse file of size bytes, so an over-cap fixture
// costs no disk.
func writeSparseFile(t *testing.T, root, name string, size int64) {
	t.Helper()

	f, err := os.Create(filepath.Join(root, name))
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := f.Truncate(size); err != nil {
		_ = f.Close()
		t.Fatalf("setup: truncate: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("setup: close: %v", err)
	}
}

// TestSafeReadFileCapped_RefusesAnOverCapFile pins the bound: one byte over maxSafeReadBytes is
// refused with ErrTooLarge in the read tools' own wording, and no bytes come back.
func TestSafeReadFileCapped_RefusesAnOverCapFile(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	size := maxSafeReadBytes + 1
	writeSparseFile(t, root, "huge.bin", size)

	got, err := SafeReadFileCapped(root, "huge.bin")

	if got != nil {
		t.Errorf("SafeReadFileCapped returned %d bytes, want none", len(got))
	}
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("SafeReadFileCapped(over cap) err = %v, want ErrTooLarge", err)
	}
	want := fmt.Sprintf("file too large: %d bytes (max %d)", size, maxSafeReadBytes)
	if err.Error() != want {
		t.Errorf("error text = %q, want %q", err.Error(), want)
	}
}

// TestSafeReadFileCapped_ReadsAFileAtTheCap is the bound's positive edge: a file of exactly
// maxSafeReadBytes is read whole.
func TestSafeReadFileCapped_ReadsAFileAtTheCap(t *testing.T) {
	root := t.TempDir()
	writeSparseFile(t, root, "edge.bin", maxSafeReadBytes)

	got, err := SafeReadFileCapped(root, "edge.bin")

	if err != nil {
		t.Fatalf("SafeReadFileCapped(at cap): %v", err)
	}
	if int64(len(got)) != maxSafeReadBytes {
		t.Errorf("read %d bytes, want %d", len(got), maxSafeReadBytes)
	}
}

// TestSafeReadFile_HasNoSizeRefusal pins that the bound is the capped variant's alone: the undo
// journal's reads go through SafeReadFile and must cover a file over the cap whole.
func TestSafeReadFile_HasNoSizeRefusal(t *testing.T) {
	root := t.TempDir()
	size := maxSafeReadBytes + 1
	writeSparseFile(t, root, "huge.bin", size)

	got, err := SafeReadFile(root, "huge.bin")

	if err != nil {
		t.Fatalf("SafeReadFile(over the capped variant's bound): %v", err)
	}
	if int64(len(got)) != size {
		t.Errorf("read %d bytes, want %d", len(got), size)
	}
}

// TestSafeOpen_ReadsWithinRoot is the open positive control: the returned handle reads the
// in-root file's content, and stays readable after SafeOpen's internal pinning root has
// been closed (a file opened through an os.Root outlives the root).
func TestSafeOpen_ReadsWithinRoot(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte("body"), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}

	f, err := SafeOpen(root, "f.txt")
	if err != nil {
		t.Fatalf("SafeOpen within root: %v", err)
	}
	defer func() { _ = f.Close() }()

	got, err := io.ReadAll(f)
	if err != nil {
		t.Fatalf("read through the handle: %v", err)
	}
	if string(got) != "body" {
		t.Errorf("content = %q, want %q", got, "body")
	}
}

// TestSafeOpen_RejectsTraversal proves a "../" escape and an absolute path outside the
// root are refused with ErrPathEscape before any fd is opened (the containment check),
// matching the other Safe helpers.
func TestSafeOpen_RejectsTraversal(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	for _, input := range []string{"../escape.txt", filepath.Join(filepath.Dir(root), "escape.txt")} {
		if _, err := SafeOpen(root, input); !errors.Is(err, ErrPathEscape) {
			t.Errorf("SafeOpen(%q) err = %v, want ErrPathEscape", input, err)
		}
	}
}

// TestSafeOpen_RefusesEscapingSymlink: a workspace component symlinked outside the root is
// refused at open time rather than followed, so no handle onto an outside file ever exists.
func TestSafeOpen_RefusesEscapingSymlink(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "id_rsa"), []byte("PRIVATE KEY"), 0o600); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "ssh")); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}

	if _, err := SafeOpen(root, "ssh/id_rsa"); !errors.Is(err, ErrPathEscape) {
		t.Fatalf("SafeOpen through escaping symlink err = %v, want ErrPathEscape", err)
	}
}

// TestSafeOpen_HandleSurvivesRename is the identity pin — the deterministic proof of what
// the racing swap probes could only show statistically: the handle SafeOpen returns is
// bound to the file that was opened, not to its name. A rename over that name while the
// handle is held (the adversarial flip the retired stat-first pattern lost to) changes
// nothing the handle sees — fstat and read through it still describe the originally-opened
// file, so a size bound decided from this descriptor cannot be bait-and-switched.
func TestSafeOpen_HandleSurvivesRename(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("original A"), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "b.txt"), []byte("impostor B, rather longer"), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}

	f, err := SafeOpen(root, "a.txt")
	if err != nil {
		t.Fatalf("SafeOpen: %v", err)
	}
	defer func() { _ = f.Close() }()

	// The flip: b.txt takes over a.txt's NAME while the handle is held. It goes through
	// os.Root.Rename — the POSIX-semantics rename the product's own writers use — since Windows'
	// plain os.Rename (MoveFileEx) refuses to replace a file another handle holds open.
	dir, err := os.OpenRoot(root)
	if err != nil {
		t.Fatalf("open root: %v", err)
	}
	defer func() { _ = dir.Close() }()
	if err := dir.Rename("b.txt", "a.txt"); err != nil {
		t.Fatalf("rename: %v", err)
	}

	info, err := f.Stat()
	if err != nil {
		t.Fatalf("fstat after rename: %v", err)
	}
	if want := int64(len("original A")); info.Size() != want {
		t.Errorf("fstat size after rename = %d, want %d (the originally-opened file)", info.Size(), want)
	}
	got, err := io.ReadAll(f)
	if err != nil {
		t.Fatalf("read after rename: %v", err)
	}
	if string(got) != "original A" {
		t.Errorf("content after rename = %q, want %q (the originally-opened file)", got, "original A")
	}
}

// TestSafeCopyFile_CopiesContentAndSourceMode is the copy primitive's positive control and its
// one departure from Fence.WriteFile's mode rule: the destination takes the SOURCE's mode even
// when it already existed with another, because copying a 0755 script that lands 0644 is a
// broken copy. Parents are created inside the fence and no staging file survives.
func TestSafeCopyFile_CopiesContentAndSourceMode(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	src := filepath.Join(root, "run.sh")
	if err := os.WriteFile(src, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := os.Chmod(src, 0o755); err != nil {
		t.Fatalf("setup chmod: %v", err)
	}

	if err := WorkspaceFence(root).CopyFile("run.sh", "bin/run.sh"); err != nil {
		t.Fatalf("Fence.CopyFile: %v", err)
	}

	dst := filepath.Join(root, "bin", "run.sh")
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("destination missing: %v", err)
	}
	if string(got) != "#!/bin/sh\n" {
		t.Errorf("destination content = %q, want the source's", got)
	}
	info, err := os.Stat(dst)
	if err != nil {
		t.Fatalf("stat destination: %v", err)
	}
	// windows: NTFS has no POSIX mode bits, so the mode is checked off Windows alone.
	if perm := info.Mode().Perm(); runtime.GOOS != "windows" && perm != 0o755 {
		t.Errorf("destination mode = %v, want the source's 0755", perm)
	}
	assertNoStagingLeftovers(t, root)
}

// TestSafeCopyFile_RefusesEscapes drives the fence from both ends — a source outside the root may
// not be read out of it, a destination outside it may not be written — and proves the refusal is
// total: nothing lands inside the workspace, nothing (not even a staging file) outside it.
func TestSafeCopyFile_RefusesEscapes(t *testing.T) {
	t.Parallel()

	outside := t.TempDir()
	root := filepath.Join(outside, "workspace")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("classified"), 0o600); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "inside.txt"), []byte("ours"), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}

	if err := WorkspaceFence(root).CopyFile("../secret.txt", "stolen.txt"); !errors.Is(err, ErrPathEscape) {
		t.Errorf("escaping source error = %v, want ErrPathEscape", err)
	}
	if err := WorkspaceFence(root).CopyFile("inside.txt", "../leaked.txt"); !errors.Is(err, ErrPathEscape) {
		t.Errorf("escaping destination error = %v, want ErrPathEscape", err)
	}
	if _, err := os.Stat(filepath.Join(root, "stolen.txt")); err == nil {
		t.Error("a refused copy wrote the outside file into the workspace")
	}
	if _, err := os.Stat(filepath.Join(outside, "leaked.txt")); err == nil {
		t.Error("a refused copy wrote outside the workspace")
	}
	assertNoStagingLeftovers(t, outside)
}

// TestSafeCopyFile_RefusesNonRegularSource: the primitive copies FILES. A directory source is
// refused before anything is staged, rather than producing whatever io.Copy makes of a directory
// descriptor on the running platform.
func TestSafeCopyFile_RefusesNonRegularSource(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "dir"), 0o755); err != nil {
		t.Fatalf("setup: %v", err)
	}

	err := WorkspaceFence(root).CopyFile("dir", "copy")
	if err == nil {
		t.Fatal("copying a directory must fail")
	}
	if !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("error = %v, want it to name the non-regular source", err)
	}
	if !errors.Is(err, ErrNotRegular) {
		t.Errorf("error = %v, want it to wrap ErrNotRegular", err)
	}
	assertNoStagingLeftovers(t, root)
}

// TestSafeCopyFileFrom_CopiesAcrossRootsWithSourceMode is the two-root positive control: a source
// read through a root pinned at ITS OWN end — a directory the destination fence knows nothing
// about, which is the read-only library case this form exists for — lands inside the destination
// root by absolute source path, with the source's content and mode and its parents created on the
// way.
func TestSafeCopyFileFrom_CopiesAcrossRootsWithSourceMode(t *testing.T) {
	t.Parallel()

	srcRoot := t.TempDir()
	dstRoot := t.TempDir()
	src := filepath.Join(srcRoot, "methodology.md")
	if err := os.WriteFile(src, []byte("# method\n"), 0o640); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := os.Chmod(src, 0o640); err != nil {
		t.Fatalf("setup chmod: %v", err)
	}

	if err := WorkspaceFence(dstRoot).CopyFileFrom(srcRoot, src, "docs/methodology.md"); err != nil {
		t.Fatalf("Fence.CopyFileFrom: %v", err)
	}

	dst := filepath.Join(dstRoot, "docs", "methodology.md")
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("destination missing: %v", err)
	}
	if string(got) != "# method\n" {
		t.Errorf("destination content = %q, want the source's", got)
	}
	info, err := os.Stat(dst)
	if err != nil {
		t.Fatalf("stat destination: %v", err)
	}
	// windows: NTFS has no POSIX mode bits, so the mode is checked off Windows alone.
	if perm := info.Mode().Perm(); runtime.GOOS != "windows" && perm != 0o640 {
		t.Errorf("destination mode = %v, want the source's 0640", perm)
	}
	assertNoStagingLeftovers(t, dstRoot)
}

// TestSafeCopyFileFrom_RefusesSourceEscapingItsOwnRoot: widening the SOURCE to a second root
// widens it to THAT root and no further. A traversal out of srcRoot and a component of srcRoot
// symlinked outside it are both refused, and the refusal is total — the outside file does not
// land in the destination root, not even as a staging file.
func TestSafeCopyFileFrom_RefusesSourceEscapingItsOwnRoot(t *testing.T) {
	t.Parallel()

	outside := t.TempDir()
	dstRoot := t.TempDir()
	srcRoot := filepath.Join(outside, "library")
	if err := os.Mkdir(srcRoot, 0o755); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("classified"), 0o600); err != nil {
		t.Fatalf("setup: %v", err)
	}
	private := filepath.Join(outside, "private")
	if err := os.Mkdir(private, 0o755); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := os.WriteFile(filepath.Join(private, "secret.txt"), []byte("classified"), 0o600); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := os.Symlink(private, filepath.Join(srcRoot, "hop")); err != nil {
		t.Fatalf("setup symlink: %v", err)
	}

	t.Run("traversal", func(t *testing.T) {
		if err := WorkspaceFence(dstRoot).CopyFileFrom(srcRoot, "../secret.txt", "stolen.txt"); !errors.Is(err, ErrPathEscape) {
			t.Errorf("escaping source error = %v, want ErrPathEscape", err)
		}
	})
	t.Run("symlinked component", func(t *testing.T) {
		if err := WorkspaceFence(dstRoot).CopyFileFrom(srcRoot, "hop/secret.txt", "stolen.txt"); !errors.Is(err, ErrPathEscape) {
			t.Errorf("symlinked-component source error = %v, want ErrPathEscape", err)
		}
	})

	if _, err := os.Stat(filepath.Join(dstRoot, "stolen.txt")); err == nil {
		t.Error("a refused copy wrote a file from outside the source root into the destination")
	}
	assertNoStagingLeftovers(t, dstRoot)
}

// TestSafeCopyFileFrom_RefusesDestinationEscapingItsOwnRoot is the other end of the same proof:
// the destination fence is unaffected by where the source came from. A traversal out of dstRoot
// and a component of dstRoot symlinked outside it are both refused, with nothing written beyond
// the destination root.
func TestSafeCopyFileFrom_RefusesDestinationEscapingItsOwnRoot(t *testing.T) {
	t.Parallel()

	srcRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(srcRoot, "payload.txt"), []byte("payload"), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}
	outside := t.TempDir()
	dstRoot := filepath.Join(outside, "workspace")
	if err := os.Mkdir(dstRoot, 0o755); err != nil {
		t.Fatalf("setup: %v", err)
	}
	drop := filepath.Join(outside, "drop")
	if err := os.Mkdir(drop, 0o755); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := os.Symlink(drop, filepath.Join(dstRoot, "out")); err != nil {
		t.Fatalf("setup symlink: %v", err)
	}

	t.Run("traversal", func(t *testing.T) {
		if err := WorkspaceFence(dstRoot).CopyFileFrom(srcRoot, "payload.txt", "../leaked.txt"); !errors.Is(err, ErrPathEscape) {
			t.Errorf("escaping destination error = %v, want ErrPathEscape", err)
		}
	})
	t.Run("symlinked component", func(t *testing.T) {
		if err := WorkspaceFence(dstRoot).CopyFileFrom(srcRoot, "payload.txt", "out/leaked.txt"); !errors.Is(err, ErrPathEscape) {
			t.Errorf("symlinked-component destination error = %v, want ErrPathEscape", err)
		}
	})

	if _, err := os.Stat(filepath.Join(outside, "leaked.txt")); err == nil {
		t.Error("a refused copy wrote outside the destination root")
	}
	if _, err := os.Stat(filepath.Join(drop, "leaked.txt")); err == nil {
		t.Error("a refused copy wrote through a symlinked component out of the destination root")
	}
	assertNoStagingLeftovers(t, outside)
}

// TestSafeCopyFileFrom_RefusesNonRegularSource: the two-root form copies FILES too — a directory
// under the source root is refused before anything is staged under the destination root.
func TestSafeCopyFileFrom_RefusesNonRegularSource(t *testing.T) {
	t.Parallel()

	srcRoot := t.TempDir()
	dstRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(srcRoot, "bundle"), 0o755); err != nil {
		t.Fatalf("setup: %v", err)
	}

	err := WorkspaceFence(dstRoot).CopyFileFrom(srcRoot, "bundle", "copy")
	if err == nil {
		t.Fatal("copying a directory must fail")
	}
	if !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("error = %v, want it to name the non-regular source", err)
	}
	if _, statErr := os.Stat(filepath.Join(dstRoot, "copy")); statErr == nil {
		t.Error("a refused copy created the destination anyway")
	}
	assertNoStagingLeftovers(t, dstRoot)
}

// TestSafeCopyFile_DelegatesWithEqualRoots pins the delegation: the one-root call is the two-root
// call with both ends at the same root, so the same copy expressed either way produces the same
// content and the same mode, and an escape is refused identically by both spellings.
func TestSafeCopyFile_DelegatesWithEqualRoots(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	src := filepath.Join(root, "a.txt")
	if err := os.WriteFile(src, []byte("payload"), 0o600); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := os.Chmod(src, 0o600); err != nil {
		t.Fatalf("setup chmod: %v", err)
	}

	if err := WorkspaceFence(root).CopyFile("a.txt", "one/b.txt"); err != nil {
		t.Fatalf("Fence.CopyFile: %v", err)
	}
	if err := WorkspaceFence(root).CopyFileFrom(root, "a.txt", "two/b.txt"); err != nil {
		t.Fatalf("Fence.CopyFileFrom: %v", err)
	}

	viaOneRoot, err := os.Stat(filepath.Join(root, "one", "b.txt"))
	if err != nil {
		t.Fatalf("one-root destination missing: %v", err)
	}
	viaTwoRoots, err := os.Stat(filepath.Join(root, "two", "b.txt"))
	if err != nil {
		t.Fatalf("two-root destination missing: %v", err)
	}
	if viaOneRoot.Mode().Perm() != viaTwoRoots.Mode().Perm() {
		t.Errorf("modes differ: one-root %v, two-root %v", viaOneRoot.Mode().Perm(), viaTwoRoots.Mode().Perm())
	}
	// windows: NTFS has no POSIX mode bits, so the mode is checked off Windows alone.
	if runtime.GOOS != "windows" && viaOneRoot.Mode().Perm() != 0o600 {
		t.Errorf("destination mode = %v, want the source's 0600", viaOneRoot.Mode().Perm())
	}
	got, err := os.ReadFile(filepath.Join(root, "two", "b.txt"))
	if err != nil || string(got) != "payload" {
		t.Fatalf("two-root destination = (%q, %v), want the source's payload", got, err)
	}

	oneRootErr := WorkspaceFence(root).CopyFile("../nothing.txt", "pulled.txt")
	twoRootErr := WorkspaceFence(root).CopyFileFrom(root, "../nothing.txt", "pulled.txt")
	if !errors.Is(oneRootErr, ErrPathEscape) || !errors.Is(twoRootErr, ErrPathEscape) {
		t.Errorf("escape errors = (%v, %v), want both ErrPathEscape", oneRootErr, twoRootErr)
	}
	assertNoStagingLeftovers(t, root)
}

// TestSafeRename_MovesWithinRootAndRefusesEscapes: the rename primitive fences BOTH names — the
// half a one-path fence would miss is renaming an in-workspace file out of the workspace — and
// creates the destination's parents the way Fence.WriteFile creates its target's.
func TestSafeRename_MovesWithinRootAndRefusesEscapes(t *testing.T) {
	t.Parallel()

	outside := t.TempDir()
	root := filepath.Join(outside, "workspace")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("payload"), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}

	if err := WorkspaceFence(root).Rename("a.txt", "sub/b.txt"); err != nil {
		t.Fatalf("Fence.Rename: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(root, "sub", "b.txt")); err != nil || string(got) != "payload" {
		t.Fatalf("destination = (%q, %v), want the moved payload", got, err)
	}
	if _, err := os.Stat(filepath.Join(root, "a.txt")); !os.IsNotExist(err) {
		t.Errorf("source survived the rename, stat error = %v", err)
	}

	if err := WorkspaceFence(root).Rename("sub/b.txt", "../escaped.txt"); !errors.Is(err, ErrPathEscape) {
		t.Errorf("escaping destination error = %v, want ErrPathEscape", err)
	}
	if err := WorkspaceFence(root).Rename("../nothing.txt", "pulled.txt"); !errors.Is(err, ErrPathEscape) {
		t.Errorf("escaping source error = %v, want ErrPathEscape", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "escaped.txt")); err == nil {
		t.Error("a refused rename moved a file out of the workspace")
	}
}

// TestSafeRemove_RemovesWithinRootAndRefusesEscapes: removal is the one operation whose mistakes
// cannot be undone, so its fence gets the same both-ends proof — an in-root name goes, an
// out-of-root name is refused with the file left standing.
func TestSafeRemove_RemovesWithinRootAndRefusesEscapes(t *testing.T) {
	t.Parallel()

	outside := t.TempDir()
	root := filepath.Join(outside, "workspace")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "gone.txt"), []byte("x"), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outside, "kept.txt"), []byte("x"), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}

	if err := WorkspaceFence(root).Remove("gone.txt"); err != nil {
		t.Fatalf("Fence.Remove: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "gone.txt")); !os.IsNotExist(err) {
		t.Errorf("file survived removal, stat error = %v", err)
	}

	if err := WorkspaceFence(root).Remove("../kept.txt"); !errors.Is(err, ErrPathEscape) {
		t.Errorf("escaping removal error = %v, want ErrPathEscape", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "kept.txt")); err != nil {
		t.Errorf("a refused removal deleted a file outside the workspace: %v", err)
	}

	if err := WorkspaceFence(root).Remove("never-existed.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("removing a missing name = %v, want an os.ErrNotExist error", err)
	}
}

// symlinkedParentFixture builds the shape the in-root symlink policy is written against: a
// workspace holding a real `.git/config`, plus a `docs → .git` directory link that redirects every
// path under `docs/` into the control plane while never leaving the root — so the fence has
// nothing to say about it. It returns the root and the absolute path of the redirect target, and
// skips the calling test on a platform without symlinks.
func symlinkedParentFixture(t *testing.T) (root, config string) {
	t.Helper()

	root = t.TempDir()
	gitDir := filepath.Join(root, ".git")
	if err := os.Mkdir(gitDir, 0o755); err != nil {
		t.Fatalf("setup: %v", err)
	}
	config = filepath.Join(gitDir, "config")
	if err := os.WriteFile(config, []byte("[core]\n"), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := os.Symlink(".git", filepath.Join(root, "docs")); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}
	return root, config
}

// TestSafeRename_RefusesSymlinkedParentOnEitherChain: a rename mutates BOTH ends — the old name is
// unlinked, the new one created — so both parent chains get the write path's refusal. Through
// `docs → .git` an unchecked rename would carry a file INTO the control plane, or carry one OUT of
// it, under a path the operator only ever saw as `docs/…`. Neither direction escapes the
// workspace, so neither may be reported as an escape; and a refused rename must leave both ends
// exactly as they were. Chains of real directories still rename.
func TestSafeRename_RefusesSymlinkedParentOnEitherChain(t *testing.T) {
	t.Parallel()

	root, config := symlinkedParentFixture(t)
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("mine"), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}

	srcErr := WorkspaceFence(root).Rename("docs/config", "stolen.txt")
	if !errors.Is(srcErr, ErrSymlinkedParent) {
		t.Fatalf("rename FROM a symlinked parent err = %v, want ErrSymlinkedParent", srcErr)
	}
	if errors.Is(srcErr, ErrPathEscape) {
		t.Errorf("refusal reported as an escape (%v); an in-root link escapes nothing", srcErr)
	}
	if !strings.Contains(srcErr.Error(), "docs") {
		t.Errorf("refusal %q does not name the symlinked component", srcErr)
	}

	dstErr := WorkspaceFence(root).Rename("notes.txt", "docs/config")
	if !errors.Is(dstErr, ErrSymlinkedParent) {
		t.Fatalf("rename INTO a symlinked parent err = %v, want ErrSymlinkedParent", dstErr)
	}
	if errors.Is(dstErr, ErrPathEscape) {
		t.Errorf("refusal reported as an escape (%v); an in-root link escapes nothing", dstErr)
	}

	got, err := os.ReadFile(config)
	if err != nil || string(got) != "[core]\n" {
		t.Errorf(".git/config = (%q, %v), want it untouched by either refusal", got, err)
	}
	if _, err := os.Stat(filepath.Join(root, "notes.txt")); err != nil {
		t.Errorf("a refused rename moved its source away: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "stolen.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused rename created its destination, stat err = %v", err)
	}

	if err := WorkspaceFence(root).Rename("notes.txt", "sub/renamed.txt"); err != nil {
		t.Fatalf("rename through real directories: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(root, "sub", "renamed.txt")); err != nil || string(got) != "mine" {
		t.Errorf("clean-chain rename = (%q, %v), want the moved payload", got, err)
	}
}

// TestSafeRemove_RefusesSymlinkedParent: an unlink lands wherever the parent chain leads, so
// removing `docs/config` through `docs → .git` erases the repository's own config while the
// operator approved a path under `docs/`. That is the write path's refusal, in its own words —
// nothing escaped the workspace — with the redirect target still standing. A name reached through
// real directories still goes.
func TestSafeRemove_RefusesSymlinkedParent(t *testing.T) {
	t.Parallel()

	root, config := symlinkedParentFixture(t)
	if err := os.WriteFile(filepath.Join(root, "gone.txt"), []byte("x"), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}

	err := WorkspaceFence(root).Remove("docs/config")
	if !errors.Is(err, ErrSymlinkedParent) {
		t.Fatalf("Fence.Remove through a symlinked parent err = %v, want ErrSymlinkedParent", err)
	}
	if errors.Is(err, ErrPathEscape) {
		t.Errorf("refusal reported as an escape (%v); an in-root link escapes nothing", err)
	}
	if _, statErr := os.Stat(config); statErr != nil {
		t.Errorf("the refused removal deleted the redirect target: %v", statErr)
	}

	if err := WorkspaceFence(root).Remove("gone.txt"); err != nil {
		t.Fatalf("removing through real directories: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "gone.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("clean-chain removal left the file behind, stat err = %v", err)
	}
}

// TestSafeCopyFileFrom_RefusesSymlinkedDestinationParentButFollowsTheSource holds the copy's
// asymmetry, which is the whole reason it takes two roots: the DESTINATION chain is a write and
// gets the refusal, while the SOURCE chain is a read and keeps following in-root links. The read
// half is load-bearing beyond this package — materialising a skill resource copies OUT of a
// configured read-only root, and a tree assembled from linked source dirs reaches its files
// through exactly such a link.
func TestSafeCopyFileFrom_RefusesSymlinkedDestinationParentButFollowsTheSource(t *testing.T) {
	t.Parallel()

	root, config := symlinkedParentFixture(t)
	if err := os.WriteFile(filepath.Join(root, "payload.txt"), []byte("mine"), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}

	err := WorkspaceFence(root).CopyFileFrom(root, "payload.txt", "docs/config")
	if !errors.Is(err, ErrSymlinkedParent) {
		t.Fatalf("copy INTO a symlinked parent err = %v, want ErrSymlinkedParent", err)
	}
	if errors.Is(err, ErrPathEscape) {
		t.Errorf("refusal reported as an escape (%v); an in-root link escapes nothing", err)
	}
	got, readErr := os.ReadFile(config)
	if readErr != nil || string(got) != "[core]\n" {
		t.Errorf(".git/config = (%q, %v), want it untouched", got, readErr)
	}
	assertNoStagingLeftovers(t, root)

	if err := WorkspaceFence(root).CopyFileFrom(root, "docs/config", "copied.txt"); err != nil {
		t.Fatalf("copy FROM a symlinked parent: %v — the read side must follow", err)
	}
	if got, err := os.ReadFile(filepath.Join(root, "copied.txt")); err != nil || string(got) != "[core]\n" {
		t.Errorf("copied.txt = (%q, %v), want the source's bytes", got, err)
	}
	assertNoStagingLeftovers(t, root)
}
