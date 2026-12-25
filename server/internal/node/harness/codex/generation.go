package codex

import (
	"encoding/json"
	"fmt"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// The app-server driver's side of a runner's generation handover (harness.Generation): a session moves between two
// generations with its State record, and runs again on the next message by resuming its thread.

var _ harness.Generation = (*Runtime)(nil)

// Drain writes no State and starts no session while on: the host moves each of its sessions to the current
// generation with its record (Release), the running ones at their turns' end. Off (the newer generation failed), it
// lists State's sessions again.
func (r *Runtime) Drain(on bool) {
	var list []stored
	if !on {
		var err error
		if list, err = r.readState(); err != nil && r.cfg.Logf != nil {
			r.cfg.Logf("%s: read %s: %v", r.cfg.Dialect, r.cfg.State, err)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.draining = on
	for _, v := range list {
		if r.sessions[v.Session] == nil {
			if s := r.restored(v); s != nil && v.listed(r.cfg.Clock.Now()) {
				r.sessions[v.Session] = s
			}
		}
	}
	r.publishLocked()
}

// Release ends the session's app-server once it works no more (the threads it spawned end with it), and gives its
// record.
func (r *Runtime) Release(id string) (json.RawMessage, error) {
	r.mu.Lock()
	s := r.sessions[id]
	r.mu.Unlock()
	if s == nil {
		return nil, &rpc.Error{Code: proto.CodeNotFound}
	}
	s.op.Lock() // no send starts a turn meanwhile
	r.mu.Lock()
	if s.row.IsSubagent {
		r.mu.Unlock()
		s.op.Unlock()
		return nil, &rpc.Error{Code: "unsupported", Message: "a spawned thread moves with its session"}
	}
	if blocker := r.quietBlockerLocked(s); blocker != "" {
		r.mu.Unlock()
		s.op.Unlock()
		if r.cfg.Logf != nil {
			r.cfg.Logf("%s: handoff session_id=%q blocker=%s", r.cfg.Dialect, id, blocker)
		}
		return nil, harness.ErrBusy
	}
	defer s.op.Unlock()
	rec := s.record()
	app := s.process
	delete(r.sessions, id)
	// An idle server may have exited before the runner drains.
	for key, t := range r.sessions {
		if t.row.IsSubagent && (app != nil && t.process == app || t.process == nil && t.row.RootSessionID == id) {
			delete(r.sessions, key)
		}
	}
	r.keepLocked()
	r.publishLocked()
	r.mu.Unlock()
	if app != nil {
		_ = app.close()
	}
	return json.Marshal(rec)
}

// Adopt lists a released session, not running: its next message resumes its thread here.
func (r *Runtime) Adopt(id string, record json.RawMessage) error {
	var v stored
	if err := json.Unmarshal(record, &v); err != nil {
		return err
	}
	if v.Session != id {
		return fmt.Errorf("%s: adopt %s: the record is %s's", r.cfg.Dialect, id, v.Session)
	}
	s := r.restored(v)
	if s == nil {
		return fmt.Errorf("%s: adopt %s: not a session to list", r.cfg.Dialect, id)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if old := r.sessions[id]; r.starts[id] != nil || old != nil && (old.process != nil || old.turn != "") {
		return harness.ErrBusy // never two app-servers for one thread
	}
	r.sessions[id] = s
	r.keepLocked()
	r.publishLocked()
	return nil
}

// Held is how many sessions it lists, and whether it drains.
func (r *Runtime) Held() (int, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.sessions), r.draining
}
