package taskman

// Pending returns the tasks still open, in list order.
func Pending(tasks []Task) []Task {
	var open []Task
	for i := 1; i < len(tasks); i++ {
		if !tasks[i].Done {
			open = append(open, tasks[i])
		}
	}
	return open
}
