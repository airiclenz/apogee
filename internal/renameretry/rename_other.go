//go:build !windows

package renameretry

import "os"

// Rename moves from over to. Outside Windows a rename over a file a reader holds open succeeds —
// the reader keeps the old inode — so there is nothing to retry (renameretry.go).
func Rename(from, to string) error {
	return os.Rename(from, to)
}
