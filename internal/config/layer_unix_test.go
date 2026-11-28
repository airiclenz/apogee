//go:build !windows

package config

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/testtime"
)

// projectReadDeadline is how long a refused read of the Project config may take before a test
// calls it wedged. A plain open of a FIFO with no writer never returns, so the pre-fix failure is
// this deadline, not an error.
var projectReadDeadline = testtime.Budget(5 * time.Second)

// readProjectLayerWithin runs readProjectLayerNotices under projectReadDeadline, failing the test
// when the read does not return in time.
func readProjectLayerWithin(t *testing.T, globalPath, projectRoot string) (bool, []string) {
	t.Helper()

	type outcome struct {
		ok      bool
		notices []string
	}
	done := make(chan outcome, 1)
	go func() {
		ok, notices := readProjectLayerNotices(t, globalPath, projectRoot)
		done <- outcome{ok: ok, notices: notices}
	}()
	select {
	case out := <-done:
		return out.ok, out.notices
	case <-time.After(projectReadDeadline):
		t.Fatalf("readProjectLayer did not return within %v: the read blocked or ran on", projectReadDeadline)
		return false, nil
	}
}

// A Project config that is not a regular file — a FIFO, which a plain open blocks on, or a link to
// a device — is refused with one notice, promptly, and never layered.
func TestReadProjectLayerRefusesANonRegularTarget(t *testing.T) {
	t.Parallel()
	cases := map[string]func(t *testing.T, path string){
		"fifo": func(t *testing.T, path string) {
			if err := syscall.Mkfifo(path, 0o600); err != nil {
				t.Skipf("mkfifo unsupported here: %v", err)
			}
			// Unblock a reader a failed run left waiting on the pipe.
			t.Cleanup(func() {
				if f, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
					_ = f.Close()
				}
			})
		},
		"link to /dev/null": func(t *testing.T, path string) {
			if err := os.Symlink(os.DevNull, path); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
		},
	}
	for name, arrange := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			globalPath, projectRoot := layerFixture(t, "workflow-retries: 2\n", "")
			arrange(t, projectFilePath(projectRoot))

			ok, notices := readProjectLayerWithin(t, globalPath, projectRoot)

			if ok {
				t.Error("readProjectLayer took a layer from a file that is not a regular file")
			}
			assertOneSkippedNotice(t, notices, projectFilePath(projectRoot), projectNotRegularReason)
		})
	}
}

// A file that stats regular at size 0 yet yields without end — procfs's pagemap — is refused with
// one notice once more than 1 MiB of it arrives, never read whole.
func TestReadProjectLayerRefusesAFileThatYieldsPastTheBound(t *testing.T) {
	t.Parallel()
	const pagemap = "/proc/self/pagemap"
	if _, err := os.Stat(pagemap); err != nil {
		t.Skipf("%s unavailable: %v", pagemap, err)
	}
	globalPath, projectRoot := layerFixture(t, "workflow-retries: 2\n", "")
	if err := os.Symlink(pagemap, projectFilePath(projectRoot)); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	ok, notices := readProjectLayerWithin(t, globalPath, projectRoot)

	if ok {
		t.Error("readProjectLayer took a layer from a file past the bound")
	}
	assertOneSkippedNotice(t, notices, filepath.Clean(projectFilePath(projectRoot)), projectTooLargeReason)
}
