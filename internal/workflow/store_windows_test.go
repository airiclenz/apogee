//go:build windows

package workflow

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/testtime"
)

// A status write over a status.json a reader holds open with os.Open — which shares read and write
// but not delete, so MoveFileEx over it fails — waits for the reader to let go and then lands: the
// write succeeds and the file holds the new phase. Before the retry this write failed, and the run
// whose `running` write met another run's Find listing every status.json ended failed before its
// child was asked (TestWorkflowCall_TwoIdenticalBackgroundSubAgentsBothRun on Windows CI).
func TestWriteStatusRetriesThroughASharingViolation(t *testing.T) {
	t.Parallel()
	store := newTestStore(t)
	status, err := store.Create(samplePlan("held"), "hash-held", storeClock)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	dir, err := store.Dir(status.ID)
	if err != nil {
		t.Fatalf("Dir: %v", err)
	}

	reader, err := os.Open(filepath.Join(dir, statusFileName))
	if err != nil {
		t.Fatalf("open status.json as a reader: %v", err)
	}
	released := make(chan struct{})
	go func() {
		defer close(released)
		// The hold is semantic — long enough that the write's first rename meets it, well inside
		// the rename retry budget (internal/renameretry) so the retry outlasts it.
		time.Sleep(testtime.Fixed(300 * time.Millisecond))
		_ = reader.Close()
	}()

	status.Phase = PhaseRunning
	if err := store.WriteStatus(status); err != nil {
		t.Fatalf("WriteStatus over a status.json a reader holds open = %v, want it to wait the reader out and land", err)
	}
	<-released

	got, err := store.ReadStatus(status.ID)
	if err != nil {
		t.Fatalf("ReadStatus: %v", err)
	}
	if got.Phase != PhaseRunning {
		t.Errorf("phase after the write = %s, want %s", got.Phase, PhaseRunning)
	}
}
