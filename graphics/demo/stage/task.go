package taskman

import "time"

// Task is one item on the list.
type Task struct {
	Title    string
	Priority int // 1 is the most urgent
	Due      time.Time
	Done     bool
}
