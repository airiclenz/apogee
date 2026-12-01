package tui

import (
	"path/filepath"
	"runtime"
	"testing"
)

// testAbsPath is slashPath — a rooted, slash-separated fixture path such as "/w" — spelled as an
// absolute path on the host: unchanged where a leading slash already roots a path, and on Windows
// rooted at the volume of the test's temp directory, since a volume-less "/w" is not absolute
// there and a workspace spelled so is no workspace at all (newWorkspaceRoot).
func testAbsPath(t *testing.T, slashPath string) string {
	t.Helper()
	if runtime.GOOS != "windows" {
		return slashPath
	}
	volumeRoot := filepath.VolumeName(t.TempDir()) + string(filepath.Separator)
	return filepath.Join(volumeRoot, filepath.FromSlash(slashPath))
}
