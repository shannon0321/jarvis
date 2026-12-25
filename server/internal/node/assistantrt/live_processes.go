package assistantrt

import "sync"

type liveProcess interface {
	comparable
	BusyForRestart() bool
}

// LiveProcesses tracks children throughout their lifetime, including startup and resident handover.
// Its zero value is ready for use.
type LiveProcesses[P liveProcess] struct {
	mu        sync.Mutex
	processes map[P]struct{}
}

func (l *LiveProcesses[P]) Track(process P) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.processes == nil {
		l.processes = make(map[P]struct{})
	}
	l.processes[process] = struct{}{}
}

func (l *LiveProcesses[P]) Untrack(process P) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.processes, process)
}

func (l *LiveProcesses[P]) Snapshot() []P {
	l.mu.Lock()
	defer l.mu.Unlock()
	processes := make([]P, 0, len(l.processes))
	for process := range l.processes {
		processes = append(processes, process)
	}
	return processes
}

// Busy checks child state after releasing the registry lock.
func (l *LiveProcesses[P]) Busy() bool {
	for _, process := range l.Snapshot() {
		if process.BusyForRestart() {
			return true
		}
	}
	return false
}

// WatchExit releases the child's resources before closing its exit receipt, then lets the owner
// publish the conversation's final state. The child remains tracked during resource cleanup.
func (l *LiveProcesses[P]) WatchExit(process P, child interface{ Wait() error }, exited chan<- struct{}, cleanup, publish func()) {
	go func() {
		_ = child.Wait()
		cleanup()
		l.Untrack(process)
		close(exited)
		publish()
	}()
}
