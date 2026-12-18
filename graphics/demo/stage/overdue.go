package taskman

import "time"

// Overdue returns the open tasks whose due date has passed. A task due today is not overdue.
func Overdue(tasks []Task, today time.Time) []Task {
	var late []Task
	for _, task := range tasks {
		if !task.Done && !task.Due.After(today) {
			late = append(late, task)
		}
	}
	return late
}
