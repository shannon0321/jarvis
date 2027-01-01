package codex

import (
	"bytes"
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
	defer r.unlockAndSend()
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
	return r.release(id, false, true, nil)
}

func (r *Runtime) Snapshot(id string) (json.RawMessage, error) {
	return r.release(id, false, false, nil)
}

func (r *Runtime) ReleaseOffline(entries []harness.OfflineTransfer, commit bool) error {
	ids := harness.ReleaseOffline(entries, commit, r.release)
	if len(ids) != 0 {
		r.mu.Lock()
		r.finishReleaseLocked(ids, nil)
		r.unlockAndSend()
	}
	return nil
}

func (r *Runtime) release(id string, offline, commit bool, expected json.RawMessage) (json.RawMessage, error) {
	r.mu.Lock()
	s := r.sessions[id]
	r.mu.Unlock()
	if s == nil {
		return nil, &rpc.Error{Code: proto.CodeNotFound}
	}
	if offline {
		if !s.op.TryLock() {
			return nil, harness.ErrBusy
		}
	} else {
		s.op.Lock()
	}
	defer s.op.Unlock()
	r.mu.Lock()
	if s.row.IsSubagent {
		r.mu.Unlock()
		return nil, &rpc.Error{Code: "unsupported", Message: "a spawned thread moves with its session"}
	}
	if offline && (s.process != nil || s.row.Status != proto.StatusOffline) {
		r.mu.Unlock()
		return nil, harness.ErrBusy
	}
	// The quiet check also rejects a session replaced since the first lookup.
	if blocker := r.quietBlockerLocked(s); blocker != "" {
		r.mu.Unlock()
		if r.cfg.Logf != nil {
			r.cfg.Logf("%s: handoff session_id=%q blocker=%s", r.cfg.Dialect, id, blocker)
		}
		return nil, harness.ErrBusy
	}
	record, err := json.Marshal(s.record())
	if err != nil || !commit {
		r.mu.Unlock()
		return record, err
	}
	if offline && !bytes.Equal(record, expected) {
		r.mu.Unlock()
		return nil, harness.ErrBusy
	}
	app := s.process
	delete(r.sessions, id)
	if !offline {
		r.finishReleaseLocked(map[string]bool{id: true}, app)
	}
	r.unlockAndSend()
	if app != nil {
		_ = app.close()
	}
	return record, nil
}

func (r *Runtime) finishReleaseLocked(ids map[string]bool, app *companion) {
	for key, t := range r.sessions {
		if t.row.IsSubagent && (app != nil && t.process == app || t.process == nil && ids[t.row.RootSessionID]) {
			delete(r.sessions, key)
		}
	}
	r.keepLocked()
	r.publishLocked()
}

func (r *Runtime) PrepareAdopt(id string, record json.RawMessage) error {
	if _, err := r.adoption(id, record); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.adoptionBusyLocked(id) {
		return harness.ErrBusy
	}
	return nil
}

// Adopt lists a released session, not running: its next message resumes its thread here.
func (r *Runtime) Adopt(id string, record json.RawMessage) error {
	s, err := r.adoption(id, record)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.unlockAndSend()
	if r.adoptionBusyLocked(id) {
		return harness.ErrBusy
	}
	if old := r.sessions[id]; old != nil && !s.row.UpdatedAt.IsZero() && s.row.UpdatedAt.Before(old.row.UpdatedAt) {
		return nil
	}
	if err := r.saveLocked(s); err != nil {
		return err
	}
	r.sessions[id] = s
	r.publishLocked()
	return nil
}

func (r *Runtime) adoption(id string, record json.RawMessage) (*companionSession, error) {
	var v stored
	if err := json.Unmarshal(record, &v); err != nil {
		return nil, err
	}
	if v.Session != id {
		return nil, fmt.Errorf("%s: adopt %s: the record is %s's", r.cfg.Dialect, id, v.Session)
	}
	s := r.restored(v)
	if s == nil {
		return nil, fmt.Errorf("%s: adopt %s: not a session to list", r.cfg.Dialect, id)
	}
	return s, nil
}

func (r *Runtime) adoptionBusyLocked(id string) bool {
	old := r.sessions[id]
	return r.starts[id] != nil || old != nil && (old.process != nil || old.turn != "")
}

func (r *Runtime) AdoptOffline(entries []harness.OfflineTransfer) error {
	batch := make([]*companionSession, len(entries))
	for i := range entries {
		e := &entries[i]
		s, err := r.adoption(e.SessionID, e.Record)
		if err != nil {
			e.Refuse(err)
			continue
		}
		batch[i] = s
	}
	r.mu.Lock()
	defer r.unlockAndSend()
	if r.draining {
		return &rpc.Error{Code: "generation_state"}
	}
	ready := batch[:0]
	for i, s := range batch {
		e := &entries[i]
		if s == nil {
			continue
		}
		if r.adoptionBusyLocked(e.SessionID) || r.starts[s.row.SourceThreadID] != nil {
			e.Refuse(harness.ErrBusy)
			continue
		}
		if old := r.sessions[e.SessionID]; old != nil {
			if s.row.UpdatedAt.Before(old.row.UpdatedAt) {
				e.Preserved = true
				continue
			}
			if e.Before != nil {
				record, err := json.Marshal(old.record())
				if err != nil {
					e.Refuse(err)
					continue
				}
				if harness.OfflineRecordFingerprint(record) != *e.Before {
					e.Preserved = true
					continue
				}
			}
		}
		ready = append(ready, s)
	}
	if len(ready) == 0 {
		return nil
	}
	if err := r.saveLocked(ready...); err != nil {
		return err
	}
	for _, s := range ready {
		r.sessions[s.row.SessionID] = s
	}
	r.publishLocked()
	return nil
}

// Held is how many sessions it lists, and whether it drains.
func (r *Runtime) Held() (int, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.sessions), r.draining
}
