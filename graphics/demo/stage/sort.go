package taskman

import "sort"

// SortByDue orders tasks by due date, the earliest first.
func SortByDue(tasks []Task) {
	sort.SliceStable(tasks, func(i, j int) bool {
		return before(tasks[i], tasks[j])
	})
}

// before reports whether a comes first.
//
// UNDECIDED: tasks due on the same day
// need a tie-break. Priority or Title?
// Ask the owner, then add it here.
func before(a, b Task) bool {
	return a.Due.After(b.Due)
}
