package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/boundedio"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/security"
)

// TestReadOpenedBounded_GrowthBackstop pins the bound step of the one-handle read: a file the
// fstat passed but whose read runs past maxFileReadBytes — one grown between the fstat and the
// read — is refused with read_file's exact too-large message, never "file not found", and never
// more than the cap+1 bytes are drained. The size it reports is a fresh fstat of the same handle,
// or the cap+1 bytes the bounded read proved are there when that fstat fails. growingFile drives
// the race deterministically, without interleaving a writer.
func TestReadOpenedBounded_GrowthBackstop(t *testing.T) {
	t.Parallel()

	const capBytes = int64(maxFileReadBytes)
	tooLarge := func(size int64) string {
		return fmt.Sprintf("file too large: %d bytes (max %d)", size, capBytes)
	}

	cases := []struct {
		name        string
		content     int64
		statSizes   []int64
		wantMessage string
	}{
		{"exactly the cap", capBytes, []int64{capBytes}, ""},
		{"grown past the cap", capBytes + 64, []int64{16, capBytes + 64}, tooLarge(capBytes + 64)},
		{"grown past the cap, re-fstat fails", capBytes + 64, []int64{16}, tooLarge(capBytes + 1)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := &growingFile{remaining: tc.content, statSizes: tc.statSizes}

			data, failMessage := readOpenedBounded(f, "grown.txt")

			if failMessage != tc.wantMessage {
				t.Errorf("failMessage = %q, want %q", failMessage, tc.wantMessage)
			}
			if tc.wantMessage == "" && int64(len(data)) != tc.content {
				t.Errorf("data = %d bytes, want all %d", len(data), tc.content)
			}
			if tc.wantMessage != "" && data != nil {
				t.Errorf("data = %d bytes, want nil on a refusal", len(data))
			}
			if drained := tc.content - f.remaining; drained > capBytes+1 {
				t.Errorf("drained %d bytes, want at most cap+1 = %d", drained, capBytes+1)
			}
		})
	}
}

// TestEscapeOrMessage_TooLargeIsNotAbsence: a bounded read's boundedio.ErrTooLarge is answered in
// its own words, never as the caller's absent-path phrasing — an oversized file reported as "file
// not found" would send the model hunting for a path that exists.
func TestEscapeOrMessage_TooLargeIsNotAbsence(t *testing.T) {
	t.Parallel()

	err := fmt.Errorf("reading: %w", boundedio.ErrTooLarge)

	if got := readFileErrorMessage(err, "big.txt"); got != err.Error() {
		t.Errorf("readFileErrorMessage = %q, want the error's own text %q", got, err.Error())
	}
}

// growingFile is an fs.File serving remaining bytes of 'a' whose Stat answers each call with the
// next of statSizes and fails once they run out — a file whose size changes under its open handle.
type growingFile struct {
	remaining int64
	statSizes []int64
}

func (g *growingFile) Read(p []byte) (int, error) {
	if g.remaining == 0 {
		return 0, io.EOF
	}
	n := min(int64(len(p)), g.remaining)
	for i := range n {
		p[i] = 'a'
	}
	g.remaining -= n
	return int(n), nil
}

func (g *growingFile) Stat() (fs.FileInfo, error) {
	if len(g.statSizes) == 0 {
		return nil, errors.New("fstat failed")
	}
	size := g.statSizes[0]
	g.statSizes = g.statSizes[1:]
	return sizedFileInfo(size), nil
}

func (g *growingFile) Close() error { return nil }

// sizedFileInfo is a regular file's fs.FileInfo reporting only its size.
type sizedFileInfo int64

func (s sizedFileInfo) Name() string       { return "grown.txt" }
func (s sizedFileInfo) Size() int64        { return int64(s) }
func (s sizedFileInfo) Mode() fs.FileMode  { return 0o644 }
func (s sizedFileInfo) ModTime() time.Time { return time.Time{} }
func (s sizedFileInfo) IsDir() bool        { return false }
func (s sizedFileInfo) Sys() any           { return nil }

// TestReadWorkspaceFileBounded_RefusesOversizeFile drives the shared body's fstat refusal:
// a file statically past maxFileReadBytes is refused with the exact model-facing message
// the twins rendered before, and its bytes are never materialised. The file is sparse (a
// Truncate with nothing written), so the test costs no 10 MiB write.
func TestReadWorkspaceFileBounded_RefusesOversizeFile(t *testing.T) {
	t.Parallel()

	root := tempRoot(t)
	f, err := os.Create(filepath.Join(root, "big.bin"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := f.Truncate(maxFileReadBytes + 1); err != nil {
		t.Fatalf("truncate: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	data, failMessage := readWorkspaceFileBounded("big.bin", root)

	if data != nil {
		t.Errorf("data = %d bytes, want nil on a refusal", len(data))
	}
	want := fmt.Sprintf("file too large: %d bytes (max %d)", int64(maxFileReadBytes)+1, int64(maxFileReadBytes))
	if failMessage != want {
		t.Errorf("failMessage = %q, want %q", failMessage, want)
	}
}

// scopeFixture builds a workspace root and one extra read-only root, each holding a file,
// and returns them beside a readScope wired over both. It is the shared setup of the
// readScope tests below.
func scopeFixture(t *testing.T) (workspace, extra string, scope readScope) {
	t.Helper()

	workspace = tempRoot(t)
	extra = tempRoot(t)
	writeFixtureFile(t, filepath.Join(workspace, "in-workspace.txt"), "workspace bytes")
	writeFixtureFile(t, filepath.Join(extra, "skill.md"), "skill bytes")

	return workspace, extra, readScope{root: workspace, mounts: ReadMounts{Roots: func() []string { return []string{extra} }}}
}

// TestReadScopeResolve pins which root a path is accepted under: the workspace first
// (relative or absolute), an extra root only for an ABSOLUTE path, and nothing else at all —
// a path under no root is refused with the workspace's own uniform escape message, whatever
// extra roots are configured.
func TestReadScopeResolve(t *testing.T) {
	t.Parallel()

	workspace, extra, scope := scopeFixture(t)
	outside := tempRoot(t)
	writeFixtureFile(t, filepath.Join(outside, "secret.txt"), "not yours")

	cases := []struct {
		name     string
		input    string
		wantRoot string // "" ⇒ the call must be refused
	}{
		{"workspace relative", "in-workspace.txt", workspace},
		{"workspace absolute", filepath.Join(workspace, "in-workspace.txt"), workspace},
		{"absolute under the extra root", filepath.Join(extra, "skill.md"), extra},
		{"the extra root itself", extra, extra},
		{"a relative name an extra root holds stays in the workspace", "skill.md", workspace},
		{"under no root", filepath.Join(outside, "secret.txt"), ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root, resolved, err := scope.resolve(tc.input)

			if tc.wantRoot == "" {
				if !errors.Is(err, ErrPathEscape) {
					t.Fatalf("resolve(%q) error = %v, want ErrPathEscape", tc.input, err)
				}
				// The refusal must read exactly as it does without any extra roots.
				_, wantErr := security.ResolveInRoot(tc.input, workspace)
				if err.Error() != wantErr.Error() {
					t.Errorf("error = %q, want the workspace's own %q", err, wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolve(%q): %v", tc.input, err)
			}
			if root != tc.wantRoot {
				t.Errorf("root = %q, want %q", root, tc.wantRoot)
			}
			target := tc.input
			if !filepath.IsAbs(target) {
				target = filepath.Join(tc.wantRoot, target)
			}
			if want := realPath(t, target); resolved != want {
				t.Errorf("resolved = %q, want %q", resolved, want)
			}
		})
	}

	// The relative case above resolves to a name the workspace does not hold; reading it must
	// report that absence rather than serving the extra root's file of the same name.
	if data, failMessage := scope.readBounded("skill.md"); failMessage != "file not found: skill.md" {
		t.Errorf("readBounded(%q) = (%q, %q), want the workspace's file-not-found", "skill.md", data, failMessage)
	}
}

// TestReadScopeWorkspaceOnlyUnchanged pins the seam's floor: a scope with no extra roots —
// nil func or a func answering an empty slice — resolves and refuses exactly as the
// single-root helper it wraps, so wiring the seam in changes nothing until a root is
// configured.
func TestReadScopeWorkspaceOnlyUnchanged(t *testing.T) {
	t.Parallel()

	workspace := tempRoot(t)
	extra := tempRoot(t)
	writeFixtureFile(t, filepath.Join(workspace, "in-workspace.txt"), "workspace bytes")
	writeFixtureFile(t, filepath.Join(extra, "skill.md"), "skill bytes")

	scopes := map[string]readScope{
		"nil func":    {root: workspace},
		"empty slice": {root: workspace, mounts: ReadMounts{Roots: func() []string { return nil }}},
	}

	for name, scope := range scopes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root, resolved, err := scope.resolve("in-workspace.txt")
			if err != nil {
				t.Fatalf("resolve in the workspace: %v", err)
			}
			if root != workspace {
				t.Errorf("root = %q, want the workspace %q", root, workspace)
			}
			if want := realPath(t, filepath.Join(workspace, "in-workspace.txt")); resolved != want {
				t.Errorf("resolved = %q, want %q", resolved, want)
			}

			outside := filepath.Join(extra, "skill.md")
			_, _, err = scope.resolve(outside)
			_, wantErr := security.ResolveInRoot(outside, workspace)
			if err == nil || err.Error() != wantErr.Error() {
				t.Errorf("resolve(%q) error = %v, want %v", outside, err, wantErr)
			}
		})
	}
}

// TestReadScopeExtraRootsAreLive pins the live contract: the func is consulted per call, so a
// root added (or withdrawn) mid-session is honoured by the very next read — no re-wiring.
func TestReadScopeExtraRootsAreLive(t *testing.T) {
	t.Parallel()

	workspace := tempRoot(t)
	extra := tempRoot(t)
	writeFixtureFile(t, filepath.Join(extra, "skill.md"), "skill bytes")

	var mounted bool
	scope := readScope{root: workspace, mounts: ReadMounts{Roots: func() []string {
		if !mounted {
			return nil
		}
		return []string{extra}
	}}}
	target := filepath.Join(extra, "skill.md")

	if _, _, err := scope.resolve(target); !errors.Is(err, ErrPathEscape) {
		t.Fatalf("resolve before the root is mounted: err = %v, want ErrPathEscape", err)
	}

	mounted = true

	root, _, err := scope.resolve(target)
	if err != nil {
		t.Fatalf("resolve after the root is mounted: %v", err)
	}
	if root != extra {
		t.Errorf("root = %q, want %q", root, extra)
	}

	mounted = false

	if _, _, err := scope.resolve(target); !errors.Is(err, ErrPathEscape) {
		t.Errorf("resolve after the root is withdrawn: err = %v, want ErrPathEscape", err)
	}
}

// TestReadScopeScratchRootIsLive pins the scratch fold: the func is consulted per call, so the
// dir the host announces on a request is the dir a read on that request accepts — under the
// ANNOUNCED spelling, a symlinked home included, because the fold resolves the spelling to its
// real path before matchRoot's real-path-only contract can drop it — while another session's
// scratch dir, a sibling under the same root, stays the workspace's own escape refusal, and a
// func answering "" adds nothing at all.
func TestReadScopeScratchRootIsLive(t *testing.T) {
	t.Parallel()

	workspace := tempRoot(t)
	scratchRoot := tempRoot(t)
	mine := filepath.Join(scratchRoot, "session-a")
	theirs := filepath.Join(scratchRoot, "session-b")
	writeFixtureFile(t, filepath.Join(mine, "probe.txt"), "probe bytes")
	writeFixtureFile(t, filepath.Join(theirs, "probe.txt"), "other session's bytes")

	// The home apogee is configured under, reached through a dotfiles link: the spelling the
	// orientation announces the scratch dir in.
	link := filepath.Join(tempRoot(t), "dotfiles-home")
	if err := os.Symlink(scratchRoot, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	announced := filepath.Join(link, "session-a")

	var scratch string
	scope := readScope{root: workspace, mounts: ReadMounts{Scratch: func() string { return scratch }}}
	spelled := filepath.Join(announced, "probe.txt")

	if _, _, err := scope.resolve(spelled); !errors.Is(err, ErrPathEscape) {
		t.Fatalf("resolve before a scratch dir is announced: err = %v, want ErrPathEscape", err)
	}

	scratch = announced

	root, resolved, err := scope.resolve(spelled)
	if err != nil {
		t.Fatalf("resolve(%q) under the announced scratch dir: %v", spelled, err)
	}
	if root != mine {
		t.Errorf("root = %q, want the scratch dir's real path %q", root, mine)
	}
	if want := filepath.Join(mine, "probe.txt"); resolved != want {
		t.Errorf("resolved = %q, want %q", resolved, want)
	}
	if data, failMessage := scope.readBounded(spelled); failMessage != "" || string(data) != "probe bytes" {
		t.Errorf("readBounded(%q) = %q, %q; want the probe's bytes and no failure", spelled, data, failMessage)
	}

	// The sibling session's dir is a path no root accepts, and its refusal is the workspace's own.
	other := filepath.Join(link, "session-b", "probe.txt")
	if _, _, err := scope.resolve(other); !errors.Is(err, ErrPathEscape) {
		t.Errorf("resolve(%q) of another session's scratch dir: err = %v, want ErrPathEscape", other, err)
	}

	// A scratch dir announced through the link but not created yet: the announced spelling is a
	// lexical prefix of nothing extraRoots folds in (that is the real path), so only the announced
	// spelling can tell absence from a fence — and a missing dir's path is absent.
	scratch = filepath.Join(link, "session-missing")
	missingScratch := filepath.Join(scratch, "x")
	_, _, err = scope.resolve(missingScratch)
	if !errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrPathEscape) {
		t.Errorf("resolve(%q) under the missing announced scratch dir: err = %v, want fs.ErrNotExist and not ErrPathEscape", missingScratch, err)
	}
	if _, failMessage := scope.readBounded(missingScratch); failMessage != "file not found: "+missingScratch {
		t.Errorf("readBounded(%q) = %q, want %q", missingScratch, failMessage, "file not found: "+missingScratch)
	}

	scratch = ""

	if _, _, err := scope.resolve(spelled); !errors.Is(err, ErrPathEscape) {
		t.Errorf("resolve after the scratch dir is withdrawn: err = %v, want ErrPathEscape", err)
	}
}

// TestReadScopeScratchRootLeavesTheHostSliceAlone pins the fold's one hazard: the scratch root is
// appended to a COPY of the extra roots, never into the spare capacity of the slice the host's
// func handed back — a host that returns its own backing array must not find a scratch dir
// written into it by a read.
func TestReadScopeScratchRootLeavesTheHostSliceAlone(t *testing.T) {
	t.Parallel()

	workspace, extra, _ := scopeFixture(t)
	scratch := tempRoot(t)
	writeFixtureFile(t, filepath.Join(scratch, "probe.txt"), "probe bytes")
	backing := make([]string, 1, 4)
	backing[0] = extra
	scope := readScope{
		root: workspace,
		mounts: ReadMounts{
			Roots:   func() []string { return backing },
			Scratch: func() string { return scratch },
		},
	}

	root, _, err := scope.resolve(filepath.Join(scratch, "probe.txt"))

	if err != nil {
		t.Fatalf("resolve under the scratch dir: %v", err)
	}
	if root != scratch {
		t.Errorf("root = %q, want the scratch dir %q", root, scratch)
	}
	if got := backing[:cap(backing)]; got[1] != "" {
		t.Errorf("the host's backing array now holds %q past its length; the fold wrote into it", got[1])
	}
	if root, _, err := scope.resolve(filepath.Join(extra, "skill.md")); err != nil || root != extra {
		t.Errorf("the extra root still serves: root = %q, err = %v; want %q", root, err, extra)
	}
}

// TestReadScopeSkipsUnusableExtraRoot pins the creation-deferred convention: a configured
// root that does not exist (or is not a directory) is skipped, so a usable root listed after it
// still serves. A path under a root that does not exist yet — one the orientation announces
// regardless — is ABSENT: it answers fs.ErrNotExist, never the workspace's escape refusal and
// never an inaccessible root, while a path outside every configured root keeps ErrPathEscape.
func TestReadScopeSkipsUnusableExtraRoot(t *testing.T) {
	t.Parallel()

	workspace, extra, _ := scopeFixture(t)
	missing := filepath.Join(tempRoot(t), "never-created")
	notADir := filepath.Join(tempRoot(t), "a-file")
	writeFixtureFile(t, notADir, "not a directory")

	scope := readScope{root: workspace, mounts: ReadMounts{Roots: func() []string { return []string{missing, notADir, extra} }}}

	root, _, err := scope.resolve(filepath.Join(extra, "skill.md"))
	if err != nil {
		t.Fatalf("resolve past the unusable roots: %v", err)
	}
	if root != extra {
		t.Errorf("root = %q, want the usable root %q", root, extra)
	}

	onlyMissing := readScope{root: workspace, mounts: ReadMounts{Roots: func() []string { return []string{missing} }}}
	for _, absent := range []string{missing, filepath.Join(missing, "skill.md")} {
		_, _, err = onlyMissing.resolve(absent)
		if !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("resolve(%q) under the missing root: err = %v, want fs.ErrNotExist", absent, err)
		}
		if errors.Is(err, ErrPathEscape) || errors.Is(err, security.ErrRootInaccessible) {
			t.Errorf("resolve(%q) under the missing root: err = %v, must be neither a fence refusal nor an inaccessible root", absent, err)
		}
	}

	// A root that exists but is not a directory is not missing: a path under it keeps the fence.
	if _, _, err := onlyMissing.resolve(filepath.Join(notADir, "x")); !errors.Is(err, ErrPathEscape) {
		t.Errorf("resolve under a configured root that is not missing: err = %v, want ErrPathEscape", err)
	}

	// A path outside the workspace and every configured root is still the workspace's refusal.
	outside := filepath.Join(tempRoot(t), "secret.txt")
	_, _, err = onlyMissing.resolve(outside)
	_, wantErr := security.ResolveInRoot(outside, workspace)
	if err == nil || err.Error() != wantErr.Error() {
		t.Errorf("resolve(%q) error = %v, want %v", outside, err, wantErr)
	}
}

// TestReadScopeRefusesSymlinkEscapingExtraRoot pins that per-root fencing survives the
// fallback: a symlink INSIDE an extra root pointing outside it is refused, exactly as one
// inside the workspace is. The extra roots widen where a read may start, never how far it
// may reach.
func TestReadScopeRefusesSymlinkEscapingExtraRoot(t *testing.T) {
	t.Parallel()

	_, extra, scope := scopeFixture(t)
	outside := tempRoot(t)
	writeFixtureFile(t, filepath.Join(outside, "secret.txt"), "not yours")

	escape := filepath.Join(extra, "escape.txt")
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), escape); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	if _, _, err := scope.resolve(escape); !errors.Is(err, ErrPathEscape) {
		t.Errorf("resolve(%q) error = %v, want ErrPathEscape", escape, err)
	}
	if _, _, err := scope.open(escape); !errors.Is(err, ErrPathEscape) {
		t.Errorf("open(%q) error = %v, want ErrPathEscape", escape, err)
	}
	if data, failMessage := scope.readBounded(escape); failMessage == "" {
		t.Errorf("readBounded(%q) returned %d bytes, want a refusal", escape, len(data))
	}
}

// TestReadScopeRefusesAnExtraRootReachedThroughASymlink is the MOUNT side of the same fence
// (audit 2026-08-25 F-13): a root that is not its own real path was never resolved by the host,
// so it never matches at all — resolve, open and readBounded all answer the workspace's own
// refusal, and the file behind the symlink stays unread. Mounting the SAME directory by its real
// path still reads, because the rule is "resolved", not "no mounts".
func TestReadScopeRefusesAnExtraRootReachedThroughASymlink(t *testing.T) {
	t.Parallel()

	workspace, target := tempRoot(t), tempRoot(t)
	writeFixtureFile(t, filepath.Join(target, "secret.txt"), "not yours")

	link := filepath.Join(tempRoot(t), "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	linked := readScope{root: workspace, mounts: ReadMounts{Roots: func() []string { return []string{link} }}}
	throughLink := filepath.Join(link, "secret.txt")

	if _, _, err := linked.resolve(throughLink); !errors.Is(err, ErrPathEscape) {
		t.Errorf("resolve(%q) error = %v, want ErrPathEscape", throughLink, err)
	}
	if _, _, err := linked.open(throughLink); !errors.Is(err, ErrPathEscape) {
		t.Errorf("open(%q) error = %v, want ErrPathEscape", throughLink, err)
	}
	if data, failMessage := linked.readBounded(throughLink); failMessage == "" {
		t.Errorf("readBounded(%q) returned %d bytes, want a refusal", throughLink, len(data))
	}

	resolvedMount := readScope{root: workspace, mounts: ReadMounts{Roots: func() []string { return []string{target} }}}
	direct := filepath.Join(target, "secret.txt")
	data, failMessage := resolvedMount.readBounded(direct)
	if failMessage != "" {
		t.Fatalf("readBounded(%q) under the resolved mount: %s", direct, failMessage)
	}
	if string(data) != "not yours" {
		t.Errorf("content = %q, want %q", data, "not yours")
	}
}

// TestReadScopeReadsAnExtraRootFileBySymlinkSpelling is the INPUT side of the mount rule above:
// the root stays its own real path, and only the path the caller SPELLS runs through a symlink —
// the shape a dotfiles-managed ~/.apogee/skills hands the model, which read_file refused while
// list_dir read it (audit 2026-08-28 F-13). The bytes come back, and locate names the real root
// beside the real file, which is what makes the fence's lexical half agree with its real half.
//
// The directory half pins what that resolution does to a REFUSAL's wording: the same spelling
// aimed at a directory is refused in the RESOLVED path's words, never the symlink's, because the
// read was pinned to the real path (readFileErrorMessage's doc states the rule).
func TestReadScopeReadsAnExtraRootFileBySymlinkSpelling(t *testing.T) {
	t.Parallel()

	workspace, extra := tempRoot(t), tempRoot(t)
	target := filepath.Join(extra, "skill", "SKILL.md")
	writeFixtureFile(t, target, "skill bytes")

	link := filepath.Join(tempRoot(t), "lib")
	if err := os.Symlink(extra, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	scope := readScope{root: workspace, mounts: ReadMounts{Roots: func() []string { return []string{extra} }}}
	spelled := filepath.Join(link, "skill", "SKILL.md")

	data, failMessage := scope.readBounded(spelled)

	if failMessage != "" {
		t.Fatalf("readBounded(%q): %s", spelled, failMessage)
	}
	if string(data) != "skill bytes" {
		t.Errorf("content = %q, want %q", data, "skill bytes")
	}

	root, located, err := scope.locate(spelled)

	if err != nil {
		t.Fatalf("locate(%q): %v", spelled, err)
	}
	if root != extra {
		t.Errorf("root = %q, want the mounted extra root %q", root, extra)
	}
	if located != target {
		t.Errorf("target = %q, want the resolved real path %q", located, target)
	}

	spelledDir := filepath.Join(link, "skill")

	data, failMessage = scope.readBounded(spelledDir)

	if len(data) != 0 {
		t.Errorf("readBounded(%q) returned %d bytes, want none", spelledDir, len(data))
	}
	if want := "not a file: " + filepath.Join(extra, "skill"); failMessage != want {
		t.Errorf("refusal = %q, want %q", failMessage, want)
	}
	if strings.Contains(failMessage, link) {
		t.Errorf("refusal %q quotes the symlink spelling %q, want the resolved path", failMessage, link)
	}
}

// TestReadScopeLocate pins the other two branches of the seam: a path the WORKSPACE accepts is
// handed on exactly as it was given — relative stays relative, absolute stays absolute, so the
// bounded read under the workspace is byte-for-byte what it was before locate existed — and a
// path no root accepts carries the workspace's own ErrPathEscape, naming the input, with
// readBounded rendering the refusal the workspace alone would have rendered.
//
// A rooted path without a volume (`\ws\in-workspace.txt`, `/nowhere/x` on Windows) resolves on
// the workspace's volume (security.OnRootVolume), so it is accepted or refused exactly as the
// same path is on POSIX. The refusal names the input `%q`-quoted, which doubles a Windows
// backslash, so the name check compares against that form.
func TestReadScopeLocate(t *testing.T) {
	t.Parallel()

	workspace, _, scope := scopeFixture(t)
	outside := tempRoot(t)
	writeFixtureFile(t, filepath.Join(outside, "secret.txt"), "not yours")
	inWorkspace := filepath.Join(workspace, "in-workspace.txt")

	for _, input := range []string{"in-workspace.txt", inWorkspace, strings.TrimPrefix(inWorkspace, filepath.VolumeName(inWorkspace))} {
		root, target, err := scope.locate(input)

		if err != nil {
			t.Fatalf("locate(%q): %v", input, err)
		}
		if root != workspace {
			t.Errorf("locate(%q) root = %q, want the workspace %q", input, root, workspace)
		}
		if target != input {
			t.Errorf("locate(%q) target = %q, want the input unchanged", input, target)
		}
	}

	for _, input := range []string{"/nowhere/x", filepath.Join(outside, "secret.txt")} {
		root, target, err := scope.locate(input)

		if !errors.Is(err, ErrPathEscape) {
			t.Fatalf("locate(%q) error = %v, want ErrPathEscape", input, err)
		}
		quoted := fmt.Sprintf("%q", input)
		if !strings.Contains(err.Error(), quoted[1:len(quoted)-1]) {
			t.Errorf("locate(%q) error %q does not name the input", input, err)
		}
		if root != "" || target != "" {
			t.Errorf("locate(%q) = (%q, %q), want both empty on a refusal", input, root, target)
		}
		if _, failMessage := scope.readBounded(input); failMessage != err.Error() {
			t.Errorf("readBounded(%q) message = %q, want the workspace refusal %q", input, failMessage, err)
		}
	}
}

// TestReadScopeOpen pins the handle half: the matched root comes back beside the file, and a
// missing file under a root that DOES contain the path keeps its own I/O error rather than
// being reported as an escape.
func TestReadScopeOpen(t *testing.T) {
	t.Parallel()

	_, extra, scope := scopeFixture(t)

	f, root, err := scope.open(filepath.Join(extra, "skill.md"))
	if err != nil {
		t.Fatalf("open under the extra root: %v", err)
	}
	defer func() { _ = f.Close() }()
	if root != extra {
		t.Errorf("root = %q, want %q", root, extra)
	}
	data, err := io.ReadAll(f)
	if err != nil {
		t.Fatalf("read the opened handle: %v", err)
	}
	if string(data) != "skill bytes" {
		t.Errorf("content = %q, want %q", data, "skill bytes")
	}

	if _, _, err := scope.open("in-workspace.txt"); err != nil {
		t.Errorf("open a workspace-relative path: %v", err)
	}
	if _, _, err := scope.open(filepath.Join(extra, "absent.md")); errors.Is(err, ErrPathEscape) {
		t.Errorf("open a missing file under the extra root: err = %v, want a plain I/O error", err)
	} else if err == nil {
		t.Error("open a missing file under the extra root: err = nil, want an I/O error")
	}
}

// TestReadScopeReadBounded pins the bounded-read variant: it picks the root, then reads with
// readWorkspaceFileBounded's contract — same content, and the same model-facing messages for
// a missing file and for a path under no root at all.
func TestReadScopeReadBounded(t *testing.T) {
	t.Parallel()

	_, extra, scope := scopeFixture(t)
	outside := tempRoot(t)
	writeFixtureFile(t, filepath.Join(outside, "secret.txt"), "not yours")

	cases := []struct {
		name        string
		input       string
		wantContent string
		wantFail    string
	}{
		{"workspace relative", "in-workspace.txt", "workspace bytes", ""},
		{"absolute under the extra root", filepath.Join(extra, "skill.md"), "skill bytes", ""},
		{
			name:     "missing under the extra root",
			input:    filepath.Join(extra, "absent.md"),
			wantFail: "file not found: " + filepath.Join(extra, "absent.md"),
		},
		{
			name:     "under no root",
			input:    filepath.Join(outside, "secret.txt"),
			wantFail: fmt.Sprintf("%v: %q", ErrPathEscape, filepath.Join(outside, "secret.txt")),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			data, failMessage := scope.readBounded(tc.input)

			if failMessage != tc.wantFail {
				t.Fatalf("failMessage = %q, want %q", failMessage, tc.wantFail)
			}
			if tc.wantFail == "" && string(data) != tc.wantContent {
				t.Errorf("content = %q, want %q", data, tc.wantContent)
			}
		})
	}
}

// TestReadScopedText pins the exported engine-side read: it serves exactly what read_file's scope
// serves — a workspace-relative path, an absolute path under a mounted root, a `mount:rel`
// reference into a virtual mount — and refuses everything else with an error that begins with the
// path the caller spelled, including the shared wordings that name no file of their own (an
// over-cap size) and a binary refusal that carries no `read_file:` prefix.
func TestReadScopedText(t *testing.T) {
	t.Parallel()

	workspace, extra, _ := scopeFixture(t)
	outside := tempRoot(t)
	writeFixtureFile(t, filepath.Join(outside, "secret.txt"), "not yours")
	writeFixtureFile(t, filepath.Join(workspace, "blob.bin"), "head\x00tail")
	writeFixtureFile(t, filepath.Join(workspace, "picture.png"), "not really a png")
	oversize := filepath.Join(workspace, "huge.txt")
	writeFixtureFile(t, oversize, "")
	if err := os.Truncate(oversize, maxFileReadBytes+1); err != nil {
		t.Fatalf("truncate: %v", err)
	}
	mounts := ReadMounts{
		Roots:   func() []string { return []string{extra} },
		Virtual: demoMount().Virtual,
	}

	cases := []struct {
		name        string
		input       string
		wantContent string
		wantFail    string // a substring the error must carry after its path prefix; "" ⇒ success
	}{
		{"workspace relative", "in-workspace.txt", "workspace bytes", ""},
		{"absolute under a mount root", filepath.Join(extra, "skill.md"), "skill bytes", ""},
		{"virtual mount reference", "demo:notes/checklist.md", "one\ntwo\nthree\n", ""},
		{"out of scope", filepath.Join(outside, "secret.txt"), "", ErrPathEscape.Error()},
		{"binary", "blob.bin", "", "binary file (9 bytes)"},
		{"missing", "absent.txt", "", "file not found: absent.txt"},
		{"oversize", "huge.txt", "", fmt.Sprintf("file too large: %d bytes", maxFileReadBytes+1)},
		{"image", "picture.png", "", "image file"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			content, err := ReadScopedText(context.Background(), workspace, mounts, tc.input)

			if tc.wantFail == "" {
				if err != nil {
					t.Fatalf("err = %v, want none", err)
				}
				if content != tc.wantContent {
					t.Errorf("content = %q, want %q", content, tc.wantContent)
				}
				return
			}
			if err == nil {
				t.Fatalf("err = nil, want a refusal carrying %q", tc.wantFail)
			}
			msg := err.Error()
			if !strings.HasPrefix(msg, tc.input+": ") || !strings.Contains(msg, tc.wantFail) {
				t.Errorf("err = %q, want %q-prefixed and carrying %q", msg, tc.input+": ", tc.wantFail)
			}
			if strings.Contains(msg, "read_file:") {
				t.Errorf("err = %q carries read_file's own prefix", msg)
			}
		})
	}
}

// TestLooksBinary pins the one sniff grep and read_file share: a NUL inside the first
// binarySniffBytes bytes says binary, a NUL past them does not (the sniff is a head test, not a
// scan), and text — empty included — passes.
func TestLooksBinary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		head []byte
		want bool
	}{
		{name: "empty is text", head: nil, want: false},
		{name: "plain text is text", head: []byte("package tools\n"), want: false},
		{name: "a NUL in the head is binary", head: []byte("\x7fELF\x02\x01\x01\x00"), want: true},
		{name: "a NUL on the last sniffed byte is binary", head: append(bytes.Repeat([]byte("a"), binarySniffBytes-1), 0), want: true},
		{name: "a NUL just past the sniff is text", head: append(bytes.Repeat([]byte("a"), binarySniffBytes), 0), want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := looksBinary(tc.head); got != tc.want {
				t.Errorf("looksBinary = %v, want %v", got, tc.want)
			}
		})
	}
}

// missingMountCase is one path a MissingMountRoot test calls its tool with: under a configured
// root that does not exist yet (absent ⇒ the tool's own not-found message, exactly), or under no
// root at all (the workspace's escape refusal, unchanged).
type missingMountCase struct {
	name   string
	path   string
	absent bool
}

// missingMountRootFixture builds what every per-tool MissingMountRoot test drives: a workspace,
// a library root and a scratch dir that are configured — and so announced by the orientation —
// but not created yet, and an existing file under no root at all.
func missingMountRootFixture(t *testing.T) (workspace string, mounts ReadMounts, cases []missingMountCase) {
	t.Helper()

	workspace = tempRoot(t)
	parent := tempRoot(t)
	library := filepath.Join(parent, "library")
	scratch := filepath.Join(parent, "scratch", "session")
	outside := tempRoot(t)
	writeFixtureFile(t, filepath.Join(outside, "notes.md"), "outside bytes")

	mounts = ReadMounts{
		Roots:   func() []string { return []string{library} },
		Scratch: func() string { return scratch },
	}
	cases = []missingMountCase{
		{name: "under a missing library root", path: filepath.Join(library, "notes.md"), absent: true},
		{name: "under a missing scratch dir", path: filepath.Join(scratch, "notes.md"), absent: true},
		{name: "outside every root", path: filepath.Join(outside, "notes.md"), absent: false},
	}
	return workspace, mounts, cases
}

// assertMissingMountRootAnswers runs each case through run and checks the answer: an absent path
// gets EXACTLY prefix+path — the tool's own not-found wording with no near misses, since no parent
// exists to look in — and a path under no root keeps ErrPathEscape's message.
func assertMissingMountRootAnswers(t *testing.T, cases []missingMountCase, prefix string, run func(t *testing.T, path string) domain.ToolResult) {
	t.Helper()

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := run(t, tc.path)

			if !result.IsError {
				t.Fatalf("IsError = false, want a refusal (content: %q)", result.Content)
			}
			if tc.absent {
				if want := prefix + tc.path; result.Content != want {
					t.Errorf("content = %q, want exactly %q", result.Content, want)
				}
				return
			}
			if !strings.Contains(result.Content, ErrPathEscape.Error()) {
				t.Errorf("content = %q, want the escape refusal %q", result.Content, ErrPathEscape.Error())
			}
		})
	}
}
