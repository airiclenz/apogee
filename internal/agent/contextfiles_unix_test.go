//go:build !windows

package agent

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/security"
	"github.com/airiclenz/apogee/internal/testtime"
)

// contextLoadDeadline is how long loading a FIFO-named context file may take before the test calls
// it wedged. A blocking open of a FIFO with no writer never returns, so the failure this guards
// against is this deadline, not an error.
var contextLoadDeadline = testtime.Budget(5 * time.Second)

// TestLoadContextFilesRefusesFIFO: a named pipe planted at a context-file name never blocks
// loading. It is booked as present-but-unreadable (ErrNotRegular), promptly, and a readable
// sibling still loads verbatim.
func TestLoadContextFilesRefusesFIFO(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeWorkspaceFile(t, dir, "CONVENTIONS.md", "conventions")
	fifo := filepath.Join(dir, "AGENTS.md")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo unsupported here: %v", err)
	}
	// Unblock a reader a failed run left waiting on the pipe.
	t.Cleanup(func() {
		if f, err := os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			_ = f.Close()
		}
	})

	done := make(chan []contextFile, 1)
	go func() { done <- loadContextFiles(dir, []string{"AGENTS.md", "CONVENTIONS.md"}) }()
	var got []contextFile
	select {
	case got = <-done:
	case <-time.After(contextLoadDeadline):
		t.Fatalf("loadContextFiles did not return within %v: the FIFO read blocked", contextLoadDeadline)
	}

	if len(got) != 2 {
		t.Fatalf("loadContextFiles returned %d entries, want 2 (the refusal and the sibling): %+v", len(got), got)
	}
	if got[0].name != "AGENTS.md" || !errors.Is(got[0].err, security.ErrNotRegular) {
		t.Errorf("first entry = %+v, want AGENTS.md unreadable with ErrNotRegular", got[0])
	}
	if got[1].name != "CONVENTIONS.md" || got[1].content != "conventions" || got[1].err != nil {
		t.Errorf("sibling entry = %+v, want CONVENTIONS.md loaded verbatim", got[1])
	}
}
