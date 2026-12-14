//go:build !windows

package tools

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/undo"
)

// The over-cap cases share the sparse fixture the edit tools' refusals plant (plantOverCapFile):
// one byte past security.SafeReadFileCapped's 64 MiB bound, costing no disk. They do not run in
// parallel, because each may hold the bound's worth of bytes in memory.

// TestWriteFile_OverwritesAnOverCapFileWithoutJournallingIt is the audit's write_file finding: an
// overwrite of a planted multi-gigabyte file read it whole twice, once for the diff and once for
// the undo pre-image. The write now reads at most the cap, still lands, keeps no journal record,
// says so in the result, and diffs as one inserted region.
func TestWriteFile_OverwritesAnOverCapFileWithoutJournallingIt(t *testing.T) {
	root := tempRoot(t)
	plantOverCapFile(t, root, "huge.txt")
	journal := undo.New()

	result, err := NewWriteFile(root).Execute(
		undo.WithJournal(context.Background(), journal),
		callWith(t, "c1", map[string]any{"path": "huge.txt", "content": "small\n"}),
	)

	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if result.IsError {
		t.Fatalf("unexpected tool error: %q", result.Content)
	}
	if got, _ := readOrAbsent(t, filepath.Join(root, "huge.txt")); got != "small\n" {
		t.Errorf("file after the write = %q, want %q", got, "small\n")
	}
	if step, ok := journal.Preview(); ok {
		t.Errorf("the over-cap overwrite was journalled: %+v", step.Changes)
	}
	// The sentence is pinned as a literal, never through overCapJournalNote, so a reworded note
	// fails here: the model must read that no copy exists anywhere and /undo cannot restore it.
	if want := "wrote 6 bytes to huge.txt; the previous content is over 64 MiB, so neither the write journal nor the workspace snapshot kept a copy of it — /undo cannot restore it"; result.Content != want {
		t.Errorf("content = %q, want %q", result.Content, want)
	}
	if want := []string{"small"}; !slices.Equal(onlyRegion(t, result).Inserted, want) {
		t.Errorf("Inserted = %q, want %q — an unread original diffs as one inserted region", onlyRegion(t, result).Inserted, want)
	}
}

// TestWriteFile_OverCapOverwriteWithoutAJournalCarriesNoNote pins the note's other half: with no
// journal recording there is no copy missing, so the sentence stays the ordinary one.
func TestWriteFile_OverCapOverwriteWithoutAJournalCarriesNoNote(t *testing.T) {
	root := tempRoot(t)
	plantOverCapFile(t, root, "huge.txt")

	result, err := NewWriteFile(root).Execute(
		context.Background(),
		callWith(t, "c1", map[string]any{"path": "huge.txt", "content": "small\n"}),
	)

	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if result.IsError {
		t.Fatalf("unexpected tool error: %q", result.Content)
	}
	if strings.Contains(result.Content, "write journal") {
		t.Errorf("content = %q, want no journal note without a journal", result.Content)
	}
	info, err := os.Stat(filepath.Join(root, "huge.txt"))
	if err != nil {
		t.Fatalf("stat after the write: %v", err)
	}
	if info.Size() != int64(len("small\n")) {
		t.Errorf("file size after the write = %d, want %d", info.Size(), len("small\n"))
	}
}

// TestWriteTarget_DeleteOfAnOverCapFileStillJournalsItsPreImage pins the cap's scope: only
// write_file's capture is bounded. delete_file has no other copy of what it removes, so its
// capture stays unbounded and an over-cap file it deletes is still journalled for /undo.
func TestWriteTarget_DeleteOfAnOverCapFileStillJournalsItsPreImage(t *testing.T) {
	root := tempRoot(t)
	plantOverCapFile(t, root, "huge.txt")

	_, changes := journalledChanges(t, NewDeleteFile(root), map[string]any{"path": "huge.txt"})

	if len(changes) != 1 {
		t.Fatalf("journal holds %d changes, want exactly 1: %+v", len(changes), changes)
	}
	if changes[0].Action != undo.ActionRestore {
		t.Errorf("previewed action = %v (%s), want %v", changes[0].Action, changes[0].Reason, undo.ActionRestore)
	}
}
