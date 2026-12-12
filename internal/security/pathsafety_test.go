package security

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestResolveInRoot_StaysWithinRoot_Resolves(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "file.txt"), []byte("x"), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}

	cases := []struct {
		name string
		in   string
	}{
		{"relative file", "file.txt"},
		{"relative nested not-yet-existing", "sub/dir/new.txt"},
		{"the root itself", "."},
		{"absolute inside root", filepath.Join(root, "file.txt")},
		{"rooted without a volume inside root", rootedWithoutVolume(filepath.Join(root, "file.txt"))},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := ResolveInRoot(tc.in, root)

			if err != nil {
				t.Fatalf("ResolveInRoot(%q) returned error: %v", tc.in, err)
			}
			realRoot := EvalRealPath(root)
			if got != realRoot && !strings.HasPrefix(got, realRoot+string(filepath.Separator)) {
				t.Errorf("resolved %q outside root %q", got, realRoot)
			}
		})
	}
}

func TestResolveInRoot_EscapesRoot_ReturnsErrPathEscape(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	cases := []struct {
		name string
		in   string
	}{
		{"parent traversal", "../escape.txt"},
		{"deep traversal", "a/b/../../../escape.txt"},
		{"absolute outside root", filepath.Dir(root)},
		{"rooted without a volume outside root", rootedWithoutVolume(filepath.Dir(root))},
		{"rooted without a volume at the volume root", string(filepath.Separator) + "nowhere"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, err := ResolveInRoot(tc.in, root)

			if !errors.Is(err, ErrPathEscape) {
				t.Fatalf("ResolveInRoot(%q) err = %v, want ErrPathEscape", tc.in, err)
			}
		})
	}
}

// TestResolveUnfenced pins the resolution of a path no fence binds (an unconfined exec call's
// workdir, ADR 0114): a relative path joins the root, an absolute one stands, every symlink is
// followed and a missing directory resolves through its nearest existing ancestor — as
// ResolveInRoot reads them — and nothing is refused for leaving the root.
func TestResolveUnfenced(t *testing.T) {
	t.Parallel()

	base := EvalRealPath(t.TempDir())
	root := filepath.Join(base, "ws")
	sib := filepath.Join(base, "sib")
	for _, dir := range []string{root, sib} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("setup: %v", err)
		}
	}
	hasSymlink := os.Symlink(sib, filepath.Join(root, "link")) == nil

	cases := []struct {
		name        string
		in          string
		want        string
		needSymlink bool
		windowsOnly bool
	}{
		{name: "a relative sibling", in: "../sib", want: sib},
		{name: "a relative path inside the root", in: ".", want: root},
		{name: "an absolute path outside the root", in: sib, want: sib},
		{name: "a symlink is followed to its target", in: "link", want: sib, needSymlink: true},
		{name: "a missing directory resolves through its existing ancestor", in: "../sib/missing", want: filepath.Join(sib, "missing")},
		// On Windows `\x` names no volume, so filepath.IsAbs reads it as relative: it must land on
		// the root's volume, never joined under the root.
		{name: "a rooted path without a volume takes the root's", in: rootedWithoutVolume(sib), want: sib, windowsOnly: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.windowsOnly && runtime.GOOS != "windows" {
				t.Skip("a rooted path without a volume exists only on Windows")
			}
			if tc.needSymlink && !hasSymlink {
				t.Skip("symlinks unsupported")
			}

			if got := ResolveUnfenced(tc.in, root); got != tc.want {
				t.Errorf("ResolveUnfenced(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestOnRootVolume pins the rule every filepath.IsAbs gate on a model-supplied path shares: a
// rooted path that names no volume takes the root's, and every other input is left as it is. The
// rows that spell a volume run only on Windows, the one OS that has volumes; on POSIX every rooted
// path is already absolute, so the helper is the identity there, which the POSIX row pins.
func TestOnRootVolume(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		input string
		root  string
		want  string
		goos  string // "" runs everywhere, "windows" only there, "posix" everywhere else
	}{
		{name: "empty input", input: "", root: "/ws", want: ""},
		{name: "relative input", input: "a/b", root: "/ws", want: "a/b"},
		{name: "POSIX absolute input", input: "/x/../y", root: "/ws", want: "/x/../y", goos: "posix"},
		{name: "backslash rooted", input: `\x\y`, root: `C:\ws`, want: `C:\x\y`, goos: "windows"},
		{name: "slash rooted is cleaned", input: "/x/../y", root: `C:\ws`, want: `C:\y`, goos: "windows"},
		{name: "rooted inside the root", input: `\ws\a`, root: `C:\ws`, want: `C:\ws\a`, goos: "windows"},
		{name: "UNC root", input: `\x`, root: `\\host\share\ws`, want: `\\host\share\x`, goos: "windows"},
		{name: "verbatim root", input: `\x`, root: `\\?\C:\ws`, want: `\\?\C:\x`, goos: "windows"},
		{name: "absolute input stands", input: `D:\x`, root: `C:\ws`, want: `D:\x`, goos: "windows"},
		{name: "drive-relative input stands", input: `D:x`, root: `C:\ws`, want: `D:x`, goos: "windows"},
		{name: "UNC input stands", input: `\\host\share\x`, root: `C:\ws`, want: `\\host\share\x`, goos: "windows"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.goos == "windows" && runtime.GOOS != "windows" {
				t.Skip("volumes exist only on Windows")
			}
			if tc.goos == "posix" && runtime.GOOS == "windows" {
				t.Skip("windows: a slash-rooted path names no volume there, so it takes the root's")
			}
			t.Parallel()

			got := OnRootVolume(tc.input, tc.root)

			if got != tc.want {
				t.Errorf("OnRootVolume(%q, %q) = %q, want %q", tc.input, tc.root, got, tc.want)
			}
		})
	}
}

// TestRootRelative_RootedWithoutVolume pins the os.Root half of the fence to the same reading as
// ResolveInRoot: a rooted path without a volume is measured on the root's volume, so one inside
// the root comes back root-relative and one outside it is refused, never joined under the root.
func TestRootRelative_RootedWithoutVolume(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	rel, err := rootRelative(rootedWithoutVolume(filepath.Join(root, "sub", "f.txt")), root)
	if err != nil || rel != filepath.Join("sub", "f.txt") {
		t.Errorf("rootRelative(inside) = (%q, %v), want (%q, nil)", rel, err, filepath.Join("sub", "f.txt"))
	}
	outside := rootedWithoutVolume(filepath.Join(filepath.Dir(root), "f.txt"))
	if _, err := rootRelative(outside, root); !errors.Is(err, ErrPathEscape) {
		t.Errorf("rootRelative(%q) err = %v, want ErrPathEscape", outside, err)
	}
}

// rootedWithoutVolume spells an absolute path without its volume (`C:\ws\a` as `\ws\a`) — on
// POSIX, which has no volumes, the path itself.
func rootedWithoutVolume(abs string) string {
	return strings.TrimPrefix(abs, filepath.VolumeName(abs))
}

// WorkspaceRelative names an already-resolved path the way a fenced open wants it: relative to the
// root, measured against the root's REAL path (a root reached through a symlink is the case a
// plain Rel gets wrong), and falling back to the absolute path rather than to a "../.."-laden name
// that a fenced open would have to refuse.
func TestWorkspaceRelative_NamesPathsWithinTheRoot(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	realRoot := EvalRealPath(root)
	outside := filepath.Join(filepath.Dir(realRoot), "elsewhere", "secret.txt")

	cases := []struct {
		name string
		path string
		want string
	}{
		{
			name: "a file in the root",
			path: filepath.Join(realRoot, "report.html"),
			want: "report.html",
		},
		{
			name: "a file in a subdirectory",
			path: filepath.Join(realRoot, "docs", "report.html"),
			want: filepath.Join("docs", "report.html"),
		},
		{
			name: "the root itself",
			path: realRoot,
			want: ".",
		},
		{
			name: "a path outside the root stays absolute rather than climbing out",
			path: outside,
			want: outside,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// The configured root, not its resolved form: on a box where it is reached through a
			// symlink (macOS /tmp) these differ, and the resolved one is what must be measured.
			if got := WorkspaceRelative(tc.path, root); got != tc.want {
				t.Errorf("WorkspaceRelative(%q, %q) = %q, want %q", tc.path, root, got, tc.want)
			}
		})
	}
}

func TestResolveInRoot_SymlinkEscape_ReturnsErrPathEscape(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(root, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}

	_, err := ResolveInRoot("link/secret.txt", root)

	if !errors.Is(err, ErrPathEscape) {
		t.Fatalf("ResolveInRoot through escaping symlink err = %v, want ErrPathEscape", err)
	}
}
