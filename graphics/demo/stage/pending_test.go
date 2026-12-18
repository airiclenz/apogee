package taskman

import "testing"

func TestPendingIncludesFirstTask(t *testing.T) {
	tasks := []Task{{Title: "write the proposal"}, {Title: "review the diff"}, {Title: "ship it", Done: true}}
	if got := Pending(tasks); len(got) != 2 {
		t.Fatalf("Pending returned %d tasks, want 2", len(got))
	}
}
