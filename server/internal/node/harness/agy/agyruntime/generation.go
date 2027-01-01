package agyruntime

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// The Antigravity driver's side of a runner's generation handover (harness.Generation): a session moves between two
// generations with its State row, and its next input starts a server of the next generation on its conversation.

var _ harness.Generation = (*Runtime)(nil)

// Drain writes no State and starts no session while on: the host moves each of its sessions to the current
// generation with its row (Release), the working ones once they are quiet. What it lists only for an older generation
// is that one's to hand over, and stays in State. Off (the newer generation failed), it lists State's sessions again.
func (r *Runtime) Drain(on bool) {
	var kept map[string]row
	beside := false
	if !on {
		var err error
		if kept, err = r.readInventory(); err != nil && r.cfg.Logf != nil {
			r.cfg.Logf("agy: read %s: %v", r.cfg.State, err)
		}
		beside = r.cfg.Elder != nil && r.cfg.Elder()
	}
	// The snapshots taken before draining reach State before Drain returns; none after.
	r.state.mu.Lock()
	r.mu.Lock()
	if on != r.draining {
		r.inventoryEpoch++
	}
	r.draining = on
	if on {
		for id := range r.elders {
			delete(r.sessions, id)
		}
		clear(r.elders)
	}
	for id, s := range kept {
		if _, has := r.sessions[id]; !has {
			r.restoreLocked(id, s)
			if beside {
				r.leaveLocked(id)
			}
		}
	}
	last := r.takeStateLocked()
	r.mu.Unlock()
	if err := r.writeStateLocked(last); err != nil && r.cfg.Logf != nil {
		r.cfg.Logf("agy: write %s: %v", r.cfg.State, err)
	}
	r.state.mu.Unlock()
	r.publish()
}

// leaveToElder is the start of a runner beside an older generation's: the sessions State holds, their servers and the
// turns under way are that one's until the host moves each here (Adopt). They are listed offline meanwhile, as the other
// drivers list what they restore. Listed idle, with a turn they could not see called lost, they took the host's calls
// away from the runner at work, and the next message started a second server on the same conversation.
func (r *Runtime) leaveToElder() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id := range r.sessions {
		r.leaveLocked(id)
	}
}

// leaveLocked leaves session id, as State has it, to the older generation. One this runner wrote itself before it was
// started again is its own: what it had under way ended with it, as at any start.
func (r *Runtime) leaveLocked(id string) {
	s := r.sessions[id]
	r.left[id] = s.UpdatedAt
	if s.Generation != "" && s.Generation == r.cfg.Generation {
		return
	}
	r.elders[id] = s
	s.clearForeground()
	s.Background, s.BackgroundWorking, s.Subagents = nil, false, nil
	r.sessions[id] = s
}

// elderGone settles what the older generation did not hand over once none runs any more (it crashed, or was killed): the
// work it had under way ended with it, and is told as lost, as that of a runner before one that starts alone is.
func (r *Runtime) elderGone() {
	r.mu.Lock()
	left := len(r.elders)
	r.mu.Unlock()
	if left == 0 || r.cfg.Elder() {
		return
	}
	r.mu.Lock()
	for id, old := range r.elders {
		if _, ok := r.sessions[id]; ok && unfinished(old) {
			r.sessions[id] = old
		}
	}
	clear(r.elders)
	r.mu.Unlock()
	r.settleOrphanedTurns()
	r.publish()
}

// Release stops the session's server once nothing of it runs or waits, and gives its row.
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
		r.finishReleaseLocked(ids)
		r.mu.Unlock()
		r.publish()
	}
	return nil
}

// OfflineSessions identifies processless sessions whose published status can still be idle.
func (r *Runtime) OfflineSessions() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var ids []string
	for id, s := range r.sessions {
		if r.publishedLocked(s) && !s.IsSubagent && r.natives[id] == nil && !running(s) && r.quietLocked(id, s) {
			ids = append(ids, id)
		}
	}
	return ids
}

func (r *Runtime) release(id string, offline, commit bool, expected json.RawMessage) (json.RawMessage, error) {
	var unlock func()
	if offline {
		var ok bool
		unlock, ok = r.attaching.TryLock(id)
		if !ok {
			return nil, harness.ErrBusy
		}
	} else {
		unlock = r.lockAttach(id)
	}
	defer unlock()
	r.mu.Lock()
	s, ok := r.sessions[id]
	if !ok {
		r.mu.Unlock()
		return nil, &rpc.Error{Code: proto.CodeNotFound}
	}
	if offline && (s.IsSubagent || r.natives[id] != nil || running(s)) {
		r.mu.Unlock()
		return nil, harness.ErrBusy
	}
	if blocker := r.quietBlockerLocked(id, s, nil); blocker != "" {
		r.mu.Unlock()
		if r.cfg.Logf != nil {
			r.cfg.Logf("agy: handoff %s held by %s", id, blocker)
		}
		return nil, harness.ErrBusy
	}
	n := r.natives[id]
	record, err := r.releaseRecordLocked(id, s)
	if err != nil || !commit {
		r.mu.Unlock()
		return record, err
	}
	if offline && !bytes.Equal(record, expected) {
		r.mu.Unlock()
		return nil, harness.ErrBusy
	}
	if n != nil {
		n.reaped = true // its exit leaves the session's work alone (watchNative)
		delete(r.natives, id)
	}
	delete(r.sessions, id)
	delete(r.live, id)
	delete(r.turns, id)
	delete(r.watermarks, id)
	delete(r.stopped, id)
	if !offline {
		r.finishReleaseLocked(map[string]bool{id: true})
	}
	r.mu.Unlock()
	if n != nil {
		_ = n.conn.Close() // stops the server: its input ends, then its process group (agyhost)
	}
	if !offline {
		r.publish()
	}
	return record, nil
}

func (r *Runtime) releaseRecordLocked(id string, s row) (json.RawMessage, error) {
	if s.hasInput() {
		s.clearForeground()
	}
	if seen, ok := r.watermarks[id]; ok {
		s.Watermark = &seen
	}
	return json.Marshal(s)
}

func (r *Runtime) finishReleaseLocked(ids map[string]bool) {
	for key, child := range r.sessions {
		if child.IsSubagent && (ids[child.ParentSessionID] || ids[child.RootSessionID]) {
			delete(r.sessions, key)
		}
	}
	if err := r.saveInventoryLocked(); err != nil && r.cfg.Logf != nil {
		r.cfg.Logf("agy: write %s: %v", r.cfg.State, err)
	}
}

func (r *Runtime) PrepareAdopt(id string, record json.RawMessage) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, err := r.adoptLocked(id, record, false, nil, true)
	return err
}

// Adopt lists a released session, not running: its next input starts a server on its conversation here. A record from
// before State's row as this runner found it is a copy that a runner kept when another one took the session over: that
// runner is rid of it, and nothing changes here. Taken for the session, it brought back the model, the mode and the
// errors of its day, and called the session this runner's while the one that serves it still had a turn.
func (r *Runtime) Adopt(id string, record json.RawMessage) error {
	entries := []harness.OfflineTransfer{{SessionID: id, Record: record}}
	if err := r.adopt(entries, false); err != nil {
		return err
	}
	if entries[0].Error != nil {
		return entries[0].Error
	}
	return nil
}

func (r *Runtime) AdoptOffline(entries []harness.OfflineTransfer) error {
	return r.adopt(entries, true)
}

func (r *Runtime) adopt(entries []harness.OfflineTransfer, offline bool) error {
	r.state.mu.Lock()
	err := r.adoptAndSave(entries, offline)
	r.state.mu.Unlock()
	if err == nil {
		r.publish()
	}
	return err
}

func (r *Runtime) adoptAndSave(entries []harness.OfflineTransfer, offline bool) error {
	adopted := make(map[string]bool, len(entries))
	var accepted bool
	r.mu.Lock()
	if offline && r.draining {
		r.mu.Unlock()
		return &rpc.Error{Code: "generation_state"}
	}
	for i := range entries {
		e := &entries[i]
		ok, err := r.adoptLocked(e.SessionID, e.Record, offline, e.Before, false)
		if err != nil {
			e.Refuse(err)
		} else {
			accepted = true
			if ok {
				adopted[e.SessionID] = true
			} else {
				e.Preserved = true
			}
		}
	}
	if len(adopted) != 0 {
		for key, child := range r.sessions {
			if child.IsSubagent && (adopted[child.ParentSessionID] || adopted[child.RootSessionID]) {
				delete(r.elders, key)
			}
		}
	}
	if len(adopted) != 0 || offline && accepted {
		if err := r.saveInventoryLocked(); err != nil {
			r.mu.Unlock()
			return err
		}
	}
	// A replay must also sync a pending snapshot left by a failed write, even when every row is already in memory.
	raw, seq := r.state.pending, r.state.seq
	r.mu.Unlock()
	if err := r.writeStateLocked(raw); err != nil {
		return err
	}
	r.mu.Lock()
	if r.state.seq == seq {
		r.state.pending = nil
	}
	r.mu.Unlock()
	return nil
}

func (r *Runtime) adoptLocked(id string, record json.RawMessage, offline bool, before *string, prepare bool) (bool, error) {
	var s row
	if err := json.Unmarshal(record, &s); err != nil {
		return false, err
	}
	if s.SessionID != id || s.IsSubagent {
		return false, fmt.Errorf("agy: adopt %s: the row is %s's", id, s.SessionID)
	}
	if s.UpdatedAt.Before(r.left[id]) {
		return false, nil
	}
	if r.natives[id] != nil || !r.quietLocked(id, s) {
		return false, harness.ErrBusy // never two servers for one conversation
	}
	if prepare {
		return false, nil
	}
	if old, ok := r.sessions[id]; ok && !old.discovered && old.TurnErrorCode != turnUnobserved {
		if _, elder := r.elders[id]; !elder {
			if (offline || !s.UpdatedAt.IsZero()) && s.UpdatedAt.Before(old.UpdatedAt) {
				return false, nil
			}
			if offline && before != nil {
				current, err := r.releaseRecordLocked(id, old)
				if err != nil {
					return false, err
				}
				if harness.OfflineRecordFingerprint(current) != *before {
					return false, nil
				}
			}
		}
	}
	if s.hasInput() {
		s.clearForeground()
	}
	r.restoreLocked(id, s)
	delete(r.elders, id)
	return true, nil
}

// Held is how many sessions the host can still ask it to release, and whether it drains. A subagent goes with its
// conversation, and a row the host was never told of (publish) stays in Antigravity's own files, where the current
// generation finds it: counting either kept a drained runner alive for good.
func (r *Runtime) Held() (sessions int, draining bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.sessions {
		if !s.IsSubagent && r.publishedLocked(s) {
			sessions++
		}
	}
	return sessions, r.draining
}
