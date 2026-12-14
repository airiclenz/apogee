//go:build windows

package renameretry

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// retryBudget bounds how long a retryable rename failure is retried before the error surfaces —
// the same bound Go's own cmd/go/internal/robustio gives a Windows rename, long enough for a
// reader to finish one read, short enough that a handle never released (an antivirus scan gone
// wrong) still fails the write rather than wedging it.
const retryBudget = 2 * time.Second

// Rename moves from over to, retrying through retryBudget while a reader holds the destination open
// without FILE_SHARE_DELETE (renameretry.go).
func Rename(from, to string) error {
	return withRetry(os.Rename, isSharingError, retryBudget, from, to)
}

// isSharingError reports whether err is one of the two errors a Windows rename gives while another
// handle has the destination open without FILE_SHARE_DELETE: ERROR_SHARING_VIOLATION, or
// ERROR_ACCESS_DENIED, which is what MoveFileEx reports for that case. Both pass once the handle
// closes; every other error is final.
func isSharingError(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_ACCESS_DENIED)
}
