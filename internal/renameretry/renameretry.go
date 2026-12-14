// Package renameretry moves a finished temp file over a file a reader may hold open. Every store
// that writes atomically (temp file + rename) ends in [Rename]: outside Windows it is os.Rename and
// nothing more, because a rename over an open file succeeds there — the reader keeps the old inode.
// On Windows a rename over a file another handle holds open without FILE_SHARE_DELETE — a reader
// in the middle of loading it, which is what os.Open and os.ReadFile are — fails with a sharing
// violation or access-denied until that handle closes, so Rename retries through those two errors
// within a two-second budget. rename_windows.go and rename_other.go hold the per-platform halves;
// the loop lives here, untagged, so its tests run on every platform.
package renameretry

import "time"

const (
	// firstBackoff is the pause after the first retryable failure; each later pause doubles it,
	// up to maxBackoff.
	firstBackoff = time.Millisecond
	// maxBackoff caps the pause between attempts, so a reader that lets go is noticed within a
	// tenth of a second however long the wait has run.
	maxBackoff = 100 * time.Millisecond
)

// withRetry calls rename(from, to) and returns its result, except that an error retryable reports
// true is retried after a short pause that doubles each time (firstBackoff up to maxBackoff) for
// as long as budget has not elapsed since the first attempt. Once the budget is spent it returns
// the last error rename gave; a nil or non-retryable result returns at once.
func withRetry(rename func(from, to string) error, retryable func(error) bool, budget time.Duration, from, to string) error {
	start := time.Now()
	backoff := firstBackoff
	for {
		err := rename(from, to)
		if err == nil || !retryable(err) {
			return err
		}
		remaining := budget - time.Since(start)
		if remaining <= 0 {
			return err
		}
		time.Sleep(min(backoff, remaining))
		backoff = min(2*backoff, maxBackoff)
	}
}
