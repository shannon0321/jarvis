package supervision

import (
	"sync"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// Launches records the current manager's in-flight starts. A durable queue claim can outlive its start.
type Launches struct {
	mu     sync.Mutex
	active map[string]int
}

// Track records a start of id until the func it returns is called.
func (l *Launches) Track(id string) func() {
	l.mu.Lock()
	if l.active == nil {
		l.active = make(map[string]int)
	}
	l.active[id]++
	l.mu.Unlock()
	return func() {
		l.mu.Lock()
		l.active[id]--
		if l.active[id] == 0 {
			delete(l.active, id)
		}
		l.mu.Unlock()
	}
}

// Active reports whether the Manager is still settling a launch for this task.
func (l *Launches) Active(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.active[id] > 0
}

func (l *Launches) State(id string, blockers []string, assigned bool, queue *TaskQueue) assistantwire.TodoLaunchState {
	if len(blockers) > 0 {
		return assistantwire.TodoLaunchWaiting
	}
	if !assigned {
		return ""
	}
	if queue != nil && !queue.Claimed {
		return assistantwire.TodoLaunchQueued
	}
	if l.Active(id) {
		return assistantwire.TodoLaunchStarting
	}
	if queue != nil {
		return assistantwire.TodoLaunchUnconfirmed
	}
	return assistantwire.TodoLaunchQueued
}
