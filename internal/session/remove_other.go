//go:build !windows

package session

// isRemoveSharingError is always false outside Windows: an unlink succeeds while a reader holds
// the file open — the reader keeps the old inode — so no removal is ever refused for it.
func isRemoveSharingError(error) bool {
	return false
}
