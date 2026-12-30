package schedagent

import (
	"sync"
	"time"
)

// ActiveRun records an in-flight or recently completed scheduled Agent run.
type ActiveRun struct {
	RunID       string
	TaskID      string
	TaskLabel   string
	Space       string
	MachineID   string
	SessionID   string
	ClientMsgID string
	PushAsked   bool
	StartedAt   time.Time
	FinishedAt  time.Time
	Reported    bool
	Done        bool
}

type runTracker struct {
	mu    sync.Mutex
	clock Clock
	grace time.Duration
	lead  time.Duration
	lag   time.Duration
	runs  map[string]*ActiveRun // keyed by RunID
}

func newRunTracker(clock Clock, grace, lead, lag time.Duration) *runTracker {
	return &runTracker{
		clock: clock,
		grace: grace,
		lead:  lead,
		lag:   lag,
		runs:  map[string]*ActiveRun{},
	}
}

func (rt *runTracker) begin(run ActiveRun) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	now := rt.clock.Now()
	rt.pruneLocked(now)
	if run.StartedAt.IsZero() {
		run.StartedAt = now
	}
	cp := run
	rt.runs[run.RunID] = &cp
}

// running is the newest unfinished run of the Agent.
func (rt *runTracker) running(machineID, sessionID string) (ActiveRun, bool) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	now := rt.clock.Now()
	rt.pruneLocked(now)
	var match *ActiveRun
	for _, r := range rt.runs {
		if r.Done || r.MachineID != machineID || r.SessionID != sessionID {
			continue
		}
		if match == nil || r.StartedAt.After(match.StartedAt) {
			match = r
		}
	}
	if match == nil {
		return ActiveRun{}, false
	}
	return *match, true
}

// markReported notes that the owner was told of the run, so its final reply is not pushed as well.
func (rt *runTracker) markReported(runID string) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if r, ok := rt.runs[runID]; ok {
		r.Reported = true
	}
}

func (rt *runTracker) complete(runID string) (ActiveRun, bool) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	now := rt.clock.Now()
	r, ok := rt.runs[runID]
	if !ok {
		return ActiveRun{}, false
	}
	r.Done = true
	r.FinishedAt = now
	out := *r
	rt.pruneLocked(now)
	return out, true
}

func (rt *runTracker) cancel(runID string) {
	rt.mu.Lock()
	delete(rt.runs, runID)
	rt.mu.Unlock()
}

func (rt *runTracker) ensure(run ActiveRun) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	now := rt.clock.Now()
	rt.pruneLocked(now)
	if existing, ok := rt.runs[run.RunID]; ok {
		if existing.MachineID == "" {
			existing.MachineID = run.MachineID
		}
		if existing.SessionID == "" {
			existing.SessionID = run.SessionID
		}
		return
	}
	if run.StartedAt.IsZero() {
		run.StartedAt = now
	}
	cp := run
	rt.runs[run.RunID] = &cp
}

// ownsFinishedTurn matches a finished Agent turn against active or recently-finished scheduled runs
// on the same machine/session so fleet_push leaves scheduled run notifications to schedagent while
// leaving user-initiated turns on the same Agent untouched.
func (rt *runTracker) ownsFinishedTurn(machineID, sessionID string, turnStart time.Time) bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	now := rt.clock.Now()
	rt.pruneLocked(now)
	for _, r := range rt.runs {
		if r.MachineID != machineID || r.SessionID != sessionID {
			continue
		}
		if turnStart.IsZero() {
			if !r.Done || now.Sub(r.FinishedAt) <= rt.grace {
				return true
			}
			continue
		}
		// A turn started after a completed scheduled run finished is a separate turn (e.g., user chat).
		if r.Done && turnStart.After(r.FinishedAt.Add(time.Second)) {
			continue
		}
		// Match turnStart around r.StartedAt: either the turn began slightly before registration (lead)
		// or after dispatch (lag, or while active if queued behind another turn).
		earliest := r.StartedAt.Add(-rt.lead)
		latest := r.StartedAt.Add(rt.lag)
		if !r.Done && now.After(latest) {
			latest = now
		}
		if r.Done && r.FinishedAt.After(latest) {
			latest = r.FinishedAt
		}
		if !turnStart.Before(earliest) && !turnStart.After(latest) {
			return true
		}
	}
	return false
}

func (rt *runTracker) pruneLocked(now time.Time) {
	for id, r := range rt.runs {
		if r.Done && now.Sub(r.FinishedAt) > rt.grace {
			delete(rt.runs, id)
		}
	}
}
