package security

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"testing"
)

// RootFS keeps every read inside its folder: a file and a relative symlink that stays inside
// read; a symlink resolving outside — relative or absolute — and an absolute symlink resolving
// inside are refused without their bytes.
func TestRootFSFencesItsFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink semantics differ on Windows")
	}
	t.Parallel()

	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.txt")
	writeRootFSFile(t, outside, "HOST SECRET")
	writeRootFSFile(t, filepath.Join(dir, "sub", "real.md"), "in the folder")
	rel, err := filepath.Rel(dir, outside)
	if err != nil {
		t.Fatal(err)
	}
	symlinkRootFS(t, filepath.Join("sub", "real.md"), filepath.Join(dir, "relative-inside.md"))
	symlinkRootFS(t, rel, filepath.Join(dir, "relative-escape.md"))
	symlinkRootFS(t, outside, filepath.Join(dir, "absolute-escape.md"))
	symlinkRootFS(t, filepath.Join(dir, "sub", "real.md"), filepath.Join(dir, "absolute-inside.md"))

	files := RootFS(dir)
	tests := []struct {
		name    string
		path    string
		wantErr bool
	}{
		{name: "a plain file reads", path: "sub/real.md"},
		{name: "a relative in-root symlink is followed", path: "relative-inside.md"},
		{name: "a relative escaping symlink is refused", path: "relative-escape.md", wantErr: true},
		{name: "an absolute escaping symlink is refused", path: "absolute-escape.md", wantErr: true},
		{name: "an absolute in-root symlink is refused", path: "absolute-inside.md", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			body, err := fs.ReadFile(files, tt.path)
			if tt.wantErr {
				if err == nil || len(body) != 0 {
					t.Errorf("ReadFile(%s) = %q, %v; want a refusal without the bytes", tt.path, body, err)
				}
				return
			}
			if err != nil || string(body) != "in the folder" {
				t.Errorf("ReadFile(%s) = %q, %v; want the folder's file", tt.path, body, err)
			}
		})
	}
}

// A folder that does not open still yields an FS — one whose every Open fails with the open
// error — so a reader holding it never mistakes it for "no folder" and falls back to another tree.
func TestRootFSServesTheOpenErrorForAMissingFolder(t *testing.T) {
	t.Parallel()

	files := RootFS(filepath.Join(t.TempDir(), "missing"))
	if files == nil {
		t.Fatal("RootFS(missing folder) = nil; want an FS that refuses every read")
	}
	for _, name := range []string{"p.md", "."} {
		_, err := files.Open(name)
		if !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("Open(%s) on a missing folder = %v; want its not-exist error", name, err)
		}
		var pathErr *fs.PathError
		if !errors.As(err, &pathErr) || pathErr.Op != "open" || pathErr.Path != name {
			t.Errorf("Open(%s) on a missing folder = %#v; want an open error naming %s", name, err, name)
		}
	}
}

// RootFS holds no handle on its folder once a call returns: after reads of every kind — a file, a
// directory listing, a stat, a walk, and an Open whose file the caller closed — the folder is
// removed at once. Windows refuses to remove a folder while any handle on it is open.
func TestRootFSHoldsNoHandleAfterACall(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "workspace")
	writeRootFSFile(t, filepath.Join(dir, "sub", "real.md"), "in the folder")
	files := RootFS(dir)

	if body, err := fs.ReadFile(files, "sub/real.md"); err != nil || string(body) != "in the folder" {
		t.Fatalf("ReadFile(sub/real.md) = %q, %v; want the folder's file", body, err)
	}
	if _, err := fs.Stat(files, "sub"); err != nil {
		t.Fatalf("Stat(sub) = %v", err)
	}
	if err := fs.WalkDir(files, ".", func(string, fs.DirEntry, error) error { return nil }); err != nil {
		t.Fatalf("WalkDir(.) = %v", err)
	}
	entries, err := fs.ReadDir(files, ".")
	if err != nil || len(entries) != 1 {
		t.Fatalf("ReadDir(.) = %v, %v; want the one folder", entries, err)
	}
	if _, err := entries[0].Info(); err != nil {
		t.Fatalf("Info of a listed entry after its call returned = %v", err)
	}
	listed := readOpenedDir(t, files, "sub")
	if len(listed) != 1 || listed[0] != "real.md" {
		t.Fatalf("an opened folder listed %v after its root closed; want [real.md]", listed)
	}

	if err := os.RemoveAll(dir); err != nil {
		t.Fatalf("RemoveAll after reads through RootFS = %v; want the folder free to remove", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Stat after RemoveAll = %v; want the folder gone", err)
	}
}

// One RootFS holds no descriptor past its call however many are built: a hundred FSes, one read
// each, leave the process's descriptor count no higher than it started (bites on Linux, where
// /proc/self/fd counts them; a root held until its finalizer would add one per FS). The garbage
// collector is held off for the loop so no finalizer can hide a leak; the count may still fall
// below its start, as the collector before the loop can close descriptors earlier tests left.
// Serial: the package's parallel tests open descriptors of their own.
func TestRootFSOpensNoDescriptorThatOutlivesItsCall(t *testing.T) {
	if _, err := os.Stat("/proc/self/fd"); err != nil {
		t.Skip("no /proc/self/fd to count descriptors on this OS")
	}

	dir := t.TempDir()
	writeRootFSFile(t, filepath.Join(dir, "p.md"), "prompt")
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	start := openDescriptors(t)
	for range 100 {
		if _, err := fs.ReadFile(RootFS(dir), "p.md"); err != nil {
			t.Fatalf("ReadFile(p.md) = %v", err)
		}
	}
	if end := openDescriptors(t); end > start {
		t.Errorf("open descriptors after 100 RootFS reads = %d, started at %d; want none left open", end, start)
	}
}

// readOpenedDir opens name through files — a call that closes its root before it returns — and
// lists the opened folder through the file alone, closing it after.
func readOpenedDir(t *testing.T, files fs.FS, name string) []string {
	t.Helper()
	file, err := files.Open(name)
	if err != nil {
		t.Fatalf("Open(%s) = %v", name, err)
	}
	defer func() { _ = file.Close() }()
	dir, ok := file.(fs.ReadDirFile)
	if !ok {
		t.Fatalf("Open(%s) = %T; want a folder that lists", name, file)
	}
	entries, err := dir.ReadDir(-1)
	if err != nil {
		t.Fatalf("ReadDir on the opened %s = %v", name, err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

// openDescriptors counts the process's open file descriptors through /proc/self/fd.
func openDescriptors(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatalf("count descriptors: %v", err)
	}
	return len(entries)
}

// writeRootFSFile writes content to path, creating its parent folders.
func writeRootFSFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// symlinkRootFS creates link pointing at target.
func symlinkRootFS(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}
