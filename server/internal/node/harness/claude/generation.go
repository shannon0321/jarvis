package claude

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// The claude driver's side of a runner's generation handover (harness.Generation): a session moves between two
// generations with its State record, and runs again on the next message by resuming its Claude session.

var _ harness.Generation = (*Runtime)(nil)

// Drain writes no State and starts no session while on: the host moves each of its sessions to the current
// generation with its record (Release), the running ones at their turns' end. Off (the newer generation failed), it
// lists State's sessions again.
func (r *Runtime) Drain(on bool) {
	r.storeMu.Lock()
	r.draining = on
	r.storeMu.Unlock()
	if on {
		return
	}
	list, err := r.readState()
	if err != nil {
		r.cfg.Logf("claude: read %s: %v", r.cfg.State, err)
	}
	for _, v := range list {
		s := r.restored(v)
		if s == nil || !v.listed(r.cfg.Clock.Now()) {
			continue
		}
		r.mu.Lock()
		_, has := r.sessions[v.Session]
		if !has {
			r.sessions[v.Session] = s
		}
		r.mu.Unlock()
		if !has {
			r.storeMu.Lock()
			r.kept[v.Session] = v
			r.storeMu.Unlock()
		}
	}
}

// quiet reports whether s holds no active turn, interaction, queued input or background work, nor an input its process
// may still be taking; s.mu is held.
func (s *session) quiet(now time.Time) bool {
	return s.quietBlocker(now) == ""
}

func (s *session) quietBlocker(now time.Time) string {
	switch {
	case s.interruption != nil:
		return "interrupt"
	case s.worker != nil && len(s.worker.cards) != 0:
		return "question_or_approval"
	case s.turn != "" || s.row.Status == proto.StatusWorking:
		return "turn"
	case s.row.Status == proto.StatusBlocked:
		return "blocked"
	case len(s.order) != 0 || len(s.row.Queued) != 0:
		return "queued_input"
	}
	if s.worker == nil {
		// Without a live worker process, background tasks, subagents, compaction and uncertain writes cannot be running.
		return ""
	}
	switch {
	case s.row.Compaction != nil && s.row.Compaction.State == proto.CompactionRunning:
		return "compaction"
	case s.row.Status != proto.StatusOffline && s.row.Facets != nil && s.row.Facets.Turn != nil && s.row.Facets.Turn.Open:
		return "turn"
	}
	if blocker := harness.SessionWorkBlocker(&s.row); blocker != "" {
		return blocker
	}
	if s.row.BackgroundWorking {
		return "background_work"
	}
	for _, in := range s.sent {
		if in.uncertain != nil && now.Sub(in.uncertainAt) < uncertainFor {
			return "uncertain_input"
		}
	}
	return ""
}

// Release stops the session's worker once it works no more, and gives its record.
func (r *Runtime) Release(id string) (json.RawMessage, error) {
	return r.release(id, false, true, nil)
}

func (r *Runtime) Snapshot(id string) (json.RawMessage, error) {
	return r.release(id, false, false, nil)
}

func (r *Runtime) ReleaseOffline(entries []harness.OfflineTransfer, commit bool) error {
	r.forgetReleased(harness.ReleaseOffline(entries, commit, r.release))
	return nil
}

func (r *Runtime) release(id string, offline, commit bool, expected json.RawMessage) (json.RawMessage, error) {
	r.mu.Lock()
	s := r.sessions[id]
	r.mu.Unlock()
	if s == nil {
		return nil, refuse("not_found")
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
	current := r.sessions[id] == s
	r.mu.Unlock()
	if !current {
		return nil, refuse("not_found")
	}
	s.mu.Lock()
	if offline && (s.worker != nil || s.row.Status != proto.StatusOffline) {
		s.mu.Unlock()
		return nil, harness.ErrBusy
	}
	now := r.cfg.Clock.Now()
	if blocker := s.quietBlocker(now); blocker != "" {
		s.mu.Unlock()
		r.cfg.Logf("claude: handoff session_id=%q blocker=%s", id, blocker)
		return nil, harness.ErrBusy
	}
	if commit && !offline && s.worker == nil {
		harness.EndWork(&s.row, now.UTC())
	}
	record, err := json.Marshal(s.record())
	if err != nil || !commit {
		s.mu.Unlock()
		return record, err
	}
	if offline && !bytes.Equal(record, expected) {
		s.mu.Unlock()
		return nil, harness.ErrBusy
	}
	w := s.worker
	s.worker = nil
	s.mu.Unlock()
	r.mu.Lock()
	delete(r.sessions, id)
	r.mu.Unlock()
	if !offline {
		r.forgetReleased(map[string]bool{id: true})
	}
	if w != nil {
		w.stop()
	}
	return record, nil
}

func (r *Runtime) forgetReleased(ids map[string]bool) {
	if len(ids) == 0 {
		return
	}
	r.storeMu.Lock()
	for id := range ids {
		delete(r.kept, id)
	}
	err := r.writeLocked()
	r.storeMu.Unlock()
	if err != nil {
		r.cfg.Logf("claude: write %s: %v", r.cfg.State, err)
	}
}

func (r *Runtime) PrepareAdopt(id string, record json.RawMessage) error {
	if _, _, err := r.adoption(id, record); err != nil {
		return err
	}
	r.mu.Lock()
	old := r.sessions[id]
	r.mu.Unlock()
	if old != nil {
		old.mu.Lock()
		defer old.mu.Unlock()
		if old.worker != nil || old.turn != "" {
			return harness.ErrBusy
		}
	}
	return nil
}

// Adopt lists a released session, not running: its next message resumes its Claude session here.
func (r *Runtime) Adopt(id string, record json.RawMessage) error {
	v, s, err := r.adoption(id, record)
	if err != nil {
		return err
	}
	_, adopted, err := r.installAdoption(id, s, false, nil)
	if err != nil || !adopted {
		return err
	}
	return r.keep(v)
}

func (r *Runtime) adoption(id string, record json.RawMessage) (stored, *session, error) {
	var v stored
	if err := json.Unmarshal(record, &v); err != nil {
		return v, nil, err
	}
	if v.Session != id {
		return v, nil, fmt.Errorf("claude: adopt %s: the record is %s's", id, v.Session)
	}
	s := r.restored(v)
	if s == nil {
		return v, nil, fmt.Errorf("claude: adopt %s: not a session to list", id)
	}
	return v, s, nil
}

func (r *Runtime) installAdoption(id string, s *session, offline bool, before *string) (*session, bool, error) {
	r.mu.Lock()
	old := r.sessions[id]
	if old == nil {
		r.sessions[id] = s
		r.mu.Unlock()
		return nil, true, nil
	}
	r.mu.Unlock()
	if offline {
		if !old.op.TryLock() {
			return nil, false, &rpc.Error{Code: "handover_contended"}
		}
	} else {
		old.op.Lock()
	}
	defer old.op.Unlock()
	old.mu.Lock()
	busy := old.worker != nil || old.turn != ""
	newer := s.row.UpdatedAt.Before(old.row.UpdatedAt)
	if !busy && before != nil && !newer {
		record, err := json.Marshal(old.record())
		if err != nil {
			old.mu.Unlock()
			return nil, false, err
		}
		newer = harness.OfflineRecordFingerprint(record) != *before
	}
	old.mu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	if busy || r.sessions[id] != old {
		return nil, false, harness.ErrBusy
	}
	if newer && (offline || !s.row.UpdatedAt.IsZero()) {
		return nil, false, nil
	}
	r.sessions[id] = s
	return old, true, nil
}

func (r *Runtime) AdoptOffline(entries []harness.OfflineTransfer) (err error) {
	type adoption struct {
		record       stored
		before, next *session
	}
	staged := make([]adoption, 0, len(entries))
	defer func() {
		if err != nil {
			r.mu.Lock()
			for _, a := range staged {
				id := a.record.Session
				if r.sessions[id] != a.next {
					continue
				}
				if a.before == nil {
					delete(r.sessions, id)
				} else {
					r.sessions[id] = a.before
				}
			}
			r.mu.Unlock()
		}
		for _, a := range staged {
			a.next.op.Unlock()
		}
	}()
	for i := range entries {
		e := &entries[i]
		v, s, err := r.adoption(e.SessionID, e.Record)
		if err != nil {
			e.Refuse(err)
			continue
		}
		s.op.Lock()
		old, adopted, installErr := r.installAdoption(e.SessionID, s, true, e.Before)
		if adopted {
			staged = append(staged, adoption{v, old, s})
		} else {
			s.op.Unlock()
			if installErr != nil {
				e.Refuse(installErr)
			} else {
				e.Preserved = true
			}
		}
	}
	if len(staged) == 0 {
		return nil
	}
	r.storeMu.Lock()
	defer r.storeMu.Unlock()
	if r.draining {
		return &rpc.Error{Code: "generation_state"}
	}
	if r.cfg.State != "" {
		before := r.kept
		r.kept = maps.Clone(before)
		for _, a := range staged {
			r.kept[a.record.Session] = a.record
		}
		if err := r.writeLocked(); err != nil {
			r.kept = before
			return err
		}
	}
	return nil
}

// Held is how many sessions it lists, and whether it drains.
func (r *Runtime) Held() (int, bool) {
	r.storeMu.Lock()
	draining := r.draining
	r.storeMu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.sessions), draining
}
