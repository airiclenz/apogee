package security

import (
	"io/fs"
	"os"
)

// RootFS returns an fs.FS pinned to dir through an os.Root, for a reader that must never leave
// the folder it was handed — a workspace, or a skill folder a repo ships.
//
// os.DirFS follows a symlink wherever it points, so a committed link to a host file reads that
// file. The root refuses every path that resolves outside dir, a relative or an absolute symlink
// alike; it follows a relative symlink that stays inside, and refuses an absolute symlink even
// when its target lies inside dir, the same in-root policy read_file applies.
//
// Every call opens its own os.Root on dir and closes it before the call returns, so the FS holds
// no handle on the folder between calls and the folder can be removed, renamed or moved the moment
// a reader is done with it — Windows refuses all three while any handle on the folder is open. A
// file Open hands back outlives the root it came through and is the caller's to close. A dir that
// will not open (missing, removed since it was announced, not a directory) fails every call with
// that open error, named by the path the call asked for: the FS is never nil, since nil would send
// a reader to its fallback and read a same-named file from the wrong tree.
func RootFS(dir string) fs.FS {
	return rootFS{dir: dir}
}

// rootFS serves the folder dir through an os.Root opened and closed per call. It implements the
// same optional interfaces os.Root's own FS does, so fs.ReadFile, fs.ReadDir, fs.Stat, fs.Lstat and
// fs.ReadLink each cost one root open rather than falling back to Open.
type rootFS struct{ dir string }

// openRoot opens the folder's root for one call. An open failure is reported as an open of name,
// the path the call asked for, so a reader's error still names the file it wanted.
func (r rootFS) openRoot(name string) (*os.Root, error) {
	root, err := os.OpenRoot(r.dir)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	return root, nil
}

// Open satisfies fs.FS. The returned file stays open after the root closes.
func (r rootFS) Open(name string) (fs.File, error) {
	root, err := r.openRoot(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return root.FS().Open(name)
}

// ReadFile satisfies fs.ReadFileFS.
func (r rootFS) ReadFile(name string) ([]byte, error) {
	root, err := r.openRoot(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return fs.ReadFile(root.FS(), name)
}

// ReadDir satisfies fs.ReadDirFS: the entries sorted by name, each carrying its file info, so an
// entry's Info never reaches back through the closed root.
func (r rootFS) ReadDir(name string) ([]fs.DirEntry, error) {
	root, err := r.openRoot(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return fs.ReadDir(root.FS(), name)
}

// Stat satisfies fs.StatFS.
func (r rootFS) Stat(name string) (fs.FileInfo, error) {
	root, err := r.openRoot(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return fs.Stat(root.FS(), name)
}

// Lstat satisfies fs.ReadLinkFS.
func (r rootFS) Lstat(name string) (fs.FileInfo, error) {
	root, err := r.openRoot(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return fs.Lstat(root.FS(), name)
}

// ReadLink satisfies fs.ReadLinkFS.
func (r rootFS) ReadLink(name string) (string, error) {
	root, err := r.openRoot(name)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	return fs.ReadLink(root.FS(), name)
}
