package taskman

import (
	"testing"
	"time"
)

func TestOverdueSkipsToday(t *testing.T) {
	today := time.Date(2027, time.January, 15, 0, 0, 0, 0, time.UTC)
	tasks := []Task{{Title: "pay the invoice", Due: today.AddDate(0, 0, -1)}, {Title: "review the diff", Due: today}}
	if got := Overdue(tasks, today); len(got) != 1 {
		t.Fatalf("Overdue returned %d tasks, want 1", len(got))
	}
}
