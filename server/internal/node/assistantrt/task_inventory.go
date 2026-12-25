package assistantrt

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// TaskInventory records an assistant's reported background work. Its owner serializes reads with updates.
type TaskInventory struct {
	tasks    []string
	observed bool
	revision uint64
}

func (i *TaskInventory) Report(tasks []string) {
	i.tasks = tasks
	i.observed = true
	i.revision++
}

func (i *TaskInventory) Invalidate() {
	i.observed = false
	i.revision++
}

func (i *TaskInventory) ClearTasks()                                { i.tasks = nil }
func (i *TaskInventory) Tasks() []string                            { return i.tasks }
func (i *TaskInventory) HasTasks() bool                             { return len(i.tasks) > 0 }
func (i *TaskInventory) ConfirmedEmpty() bool                       { return i.observed && !i.HasTasks() }
func (i *TaskInventory) Evidence() (observed bool, revision uint64) { return i.observed, i.revision }

// DecodeClaudeTasks requires an explicit array of task objects. A missing or null list gives no idle evidence.
func DecodeClaudeTasks(raw json.RawMessage) ([]string, error) {
	var event *[]*struct {
		Description string `json:"description"`
	}
	if err := json.Unmarshal(raw, &event); err != nil || event == nil {
		return nil, errors.New("explicit background task list unavailable")
	}
	tasks := make([]string, 0, len(*event))
	for _, item := range *event {
		if item == nil {
			return nil, errors.New("background task entry is not an object")
		}
		tasks = append(tasks, item.Description)
	}
	return tasks, nil
}

type ClaudeTaskProbe interface {
	TaskEvidence() (observed bool, revision uint64)
	InitializeTasks(context.Context) error
}

// SyncClaudeTasks asks for an initial inventory. Claude emits a snapshot after a repeated initialize;
// older clients can leave the inventory unknown.
func SyncClaudeTasks(ctx context.Context, process ClaudeTaskProbe, now func() time.Time, sleep func(time.Duration)) {
	for range 2 {
		observed, revision := process.TaskEvidence()
		if observed {
			return
		}
		if err := process.InitializeTasks(ctx); err != nil {
			return
		}
		deadline := now().Add(2 * time.Second)
		for now().Before(deadline) && ctx.Err() == nil {
			_, current := process.TaskEvidence()
			if current != revision {
				break
			}
			sleep(10 * time.Millisecond)
		}
	}
}
