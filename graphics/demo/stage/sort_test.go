package taskman

import (
	"testing"
	"time"
)

func TestSortByDueEarliestFirst(t *testing.T) {
	day := time.Date(2027, time.January, 15, 0, 0, 0, 0, time.UTC)
	tasks := []Task{{Title: "ship it", Due: day.AddDate(0, 0, 7)}, {Title: "review the diff", Due: day}}
	SortByDue(tasks)
	if tasks[0].Title != "review the diff" {
		t.Fatalf("first task = %q, want %q", tasks[0].Title, "review the diff")
	}
}
