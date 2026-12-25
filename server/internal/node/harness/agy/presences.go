package agy

import (
	"os"
	"path/filepath"
	"sync"
	"time"
)

// presenceEvery is how long one listing of a data root's presence directory answers PresenceHeld for a list rebuild.
const presenceEvery = time.Second

// presences is the presence directory as listed at most presenceEvery ago, with the locks probed since.
type presences struct {
	mu    sync.Mutex
	data  string
	at    time.Time
	locks map[string]int8 // lock file → 0 not probed yet, 1 held, -1 not held
}

// PresenceHeld is PresenceHeld(data, id) for a list of many conversations: one listing of the presence directory a
// second answers every conversation without a lock file (most of them) with no system call, and each lock file is
// probed once in that second. A send's check (agyhost.Manager.CheckPresence) asks PresenceHeld itself.
func (r *Reader) PresenceHeld(data, id string) bool {
	p := &r.presence
	p.mu.Lock()
	defer p.mu.Unlock()
	now := r.clock.Now()
	if p.locks == nil || p.data != data || now.Sub(p.at) >= presenceEvery || now.Before(p.at) {
		entries, _ := os.ReadDir(filepath.Join(data, "presence"))
		p.data, p.at, p.locks = data, now, make(map[string]int8, len(entries))
		for _, entry := range entries {
			p.locks[entry.Name()] = 0
		}
	}
	name := id + ".lock"
	state, listed := p.locks[name]
	if !listed {
		return false
	}
	if state == 0 {
		state = -1
		if PresenceHeld(data, id) {
			state = 1
		}
		p.locks[name] = state
	}
	return state == 1
}
