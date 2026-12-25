// Package interruptbatch gathers interrupted receipts with the same cause in one conversation into batches
// (assistant/interruptions.go): what a batch's head says of the whole batch, one entry per task.
package interruptbatch

import "time"

// Cut is one interrupted receipt: its id, its task, the task's title and computer, the cause that cut it off, how its
// task was dealt with since (its resolution) and when it was written.
type Cut struct {
	Receipt, TodoID string    `json:"-"`
	Title           string    `json:"title"`
	Machine         string    `json:"machine,omitempty"`
	Cause           string    `json:"cause,omitempty"`
	Resolution      string    `json:"resolution,omitempty"`
	At              time.Time `json:"-"`
}

// Pending is the resolution of a cut nobody dealt with yet.
const Pending = "pending"

// Batch is what a batch's head says of the whole batch.
type Batch struct {
	Cause string `json:"cause"`
	// Machine: the computer every task of the batch ran on; left out when they ran on several.
	Machine  string  `json:"machine,omitempty"`
	Total    int     `json:"total"`
	Pending  int     `json:"pending"`
	Resolved int     `json:"resolved"`
	Tasks    []Entry `json:"tasks"`
}

// Entry is one interrupted task of a batch, in the order they were cut off.
type Entry struct {
	Receipt    string `json:"receipt"`
	TodoID     string `json:"todo_id"`
	Title      string `json:"title"`
	Resolution string `json:"resolution"`
	At         string `json:"at"`
}

// Distinct is how many tasks group's cuts are of.
func Distinct(group []Cut) int {
	seen := map[string]bool{}
	for _, c := range group {
		seen[c.TodoID] = true
	}
	return len(seen)
}

// Of is the batch of all (its cuts in the order they were cut off, the head first; its cause is the head's). A task
// cut off twice within the batch (Continue, then cut off again) counts once, as its latest cut says; the earlier one
// reads resumed anyway (a later receipt exists).
func Of(all []Cut) Batch {
	latest := map[string]int{}
	for i, c := range all {
		latest[c.TodoID] = i
	}
	group := make([]Cut, 0, len(all))
	for i, c := range all {
		if latest[c.TodoID] == i {
			group = append(group, c)
		}
	}
	b := Batch{Cause: all[0].Cause, Total: len(group), Tasks: make([]Entry, 0, len(group))}
	same := true
	for _, c := range group {
		b.Tasks = append(b.Tasks, Entry{Receipt: c.Receipt, TodoID: c.TodoID, Title: c.Title, Resolution: c.Resolution,
			At: c.At.UTC().Format(time.RFC3339Nano)})
		if c.Resolution == Pending {
			b.Pending++
		} else {
			b.Resolved++
		}
		if c.Machine != group[0].Machine {
			same = false
		}
	}
	if same {
		b.Machine = group[0].Machine
	}
	return b
}
