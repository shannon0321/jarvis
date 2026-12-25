package claude

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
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
	if s.interruption != nil {
		return false
	}
	if s.worker == nil {
		// Without a live worker process, background tasks, subagents, compaction and uncertain writes cannot be running.
		return s.turn == "" && s.row.Status != proto.StatusWorking && s.row.Status != proto.StatusBlocked && len(s.order) == 0 && len(s.row.Queued) == 0
	}
	if s.turn != "" || s.row.Status == proto.StatusWorking || s.row.Status == proto.StatusBlocked ||
		s.row.AtWork() || len(s.row.Background) != 0 || s.row.BackgroundWorking || len(s.row.Queued) != 0 || len(s.order) != 0 ||
		s.row.PendingInteractions > 0 || len(s.worker.cards) != 0 ||
		s.row.Compaction != nil && s.row.Compaction.State == proto.CompactionRunning ||
		s.row.Status != proto.StatusOffline && s.row.Facets != nil && s.row.Facets.Turn != nil && s.row.Facets.Turn.Open {
		return false
	}
	for _, in := range s.sent {
		if in.uncertain != nil && now.Sub(in.uncertainAt) < uncertainFor {
			return false
		}
	}
	return true
}

// Release stops the session's worker once it works no more, and gives its record.
func (r *Runtime) Release(id string) (json.RawMessage, error) {
	r.mu.Lock()
	s := r.sessions[id]
	r.mu.Unlock()
	if s == nil {
		return nil, refuse("not_found")
	}
	s.op.Lock() // no send starts a turn meanwhile
	defer s.op.Unlock()
	s.mu.Lock()
	now := r.cfg.Clock.Now()
	if !s.quiet(now) {
		s.mu.Unlock()
		return nil, harness.ErrBusy
	}
	if s.worker == nil {
		harness.EndWork(&s.row, now.UTC())
	}
	rec := s.record()
	w := s.worker
	s.worker = nil
	s.mu.Unlock()
	r.mu.Lock()
	delete(r.sessions, id)
	r.mu.Unlock()
	r.storeMu.Lock()
	delete(r.kept, id)
	err := r.writeLocked()
	r.storeMu.Unlock()
	if err != nil {
		r.cfg.Logf("claude: write %s: %v", r.cfg.State, err)
	}
	if w != nil {
		w.stop()
	}
	return json.Marshal(rec)
}

// Adopt lists a released session, not running: its next message resumes its Claude session here.
func (r *Runtime) Adopt(id string, record json.RawMessage) error {
	var v stored
	if err := json.Unmarshal(record, &v); err != nil {
		return err
	}
	if v.Session != id {
		return fmt.Errorf("claude: adopt %s: the record is %s's", id, v.Session)
	}
	s := r.restored(v)
	if s == nil {
		return fmt.Errorf("claude: adopt %s: not a session to list", id)
	}
	r.mu.Lock()
	old := r.sessions[id]
	r.mu.Unlock()
	if old != nil {
		old.mu.Lock()
		runs := old.worker != nil || old.turn != ""
		old.mu.Unlock()
		if runs {
			return harness.ErrBusy // never two workers for one conversation
		}
	}
	r.mu.Lock()
	r.sessions[id] = s
	r.mu.Unlock()
	return r.keep(v)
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
