package agyruntime

import (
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
	unlock := r.lockAttach(id) // no input takes the server between the check and its removal (as the idle reaper)
	defer unlock()
	r.mu.Lock()
	s, ok := r.sessions[id]
	if !ok {
		r.mu.Unlock()
		return nil, &rpc.Error{Code: proto.CodeNotFound}
	}
	if blocker := r.quietBlockerLocked(id, s, nil); blocker != "" {
		r.mu.Unlock()
		if r.cfg.Logf != nil {
			r.cfg.Logf("agy: handoff %s held by %s", id, blocker)
		}
		return nil, harness.ErrBusy
	}
	if s.hasInput() {
		s.clearForeground()
	}
	n := r.natives[id]
	if seen, ok := r.watermarks[id]; ok {
		s.Watermark = &seen
	}
	if n != nil {
		n.reaped = true // its exit leaves the session's work alone (watchNative)
		delete(r.natives, id)
	}
	delete(r.sessions, id)
	for key, child := range r.sessions { // a conversation's subagents are listed with it, and end with its server
		if child.IsSubagent && (child.ParentSessionID == id || child.RootSessionID == id) {
			delete(r.sessions, key)
		}
	}
	delete(r.live, id)
	delete(r.turns, id)
	delete(r.watermarks, id)
	delete(r.stopped, id)
	err := r.saveInventoryLocked()
	r.mu.Unlock()
	if n != nil {
		_ = n.conn.Close() // stops the server: its input ends, then its process group (agyhost)
	}
	if err != nil && r.cfg.Logf != nil {
		r.cfg.Logf("agy: write %s: %v", r.cfg.State, err)
	}
	r.publish()
	return json.Marshal(s)
}

// Adopt lists a released session, not running: its next input starts a server on its conversation here. A record from
// before State's row as this runner found it is a copy that a runner kept when another one took the session over: that
// runner is rid of it, and nothing changes here. Taken for the session, it brought back the model, the mode and the
// errors of its day, and called the session this runner's while the one that serves it still had a turn.
func (r *Runtime) Adopt(id string, record json.RawMessage) error {
	var s row
	if err := json.Unmarshal(record, &s); err != nil {
		return err
	}
	if s.SessionID != id {
		return fmt.Errorf("agy: adopt %s: the row is %s's", id, s.SessionID)
	}
	r.mu.Lock()
	if s.UpdatedAt.Before(r.left[id]) {
		r.mu.Unlock()
		return nil
	}
	if r.natives[id] != nil || !r.quietLocked(id, s) {
		r.mu.Unlock()
		return harness.ErrBusy // never two servers for one conversation
	}
	if s.hasInput() {
		s.clearForeground()
	}
	r.restoreLocked(id, s)
	delete(r.elders, id)
	for key, child := range r.sessions { // its subagents came with it
		if child.IsSubagent && (child.ParentSessionID == id || child.RootSessionID == id) {
			delete(r.elders, key)
		}
	}
	err := r.saveInventoryLocked()
	r.mu.Unlock()
	if err == nil {
		err = r.syncState() // the adopted row is this generation's once State holds it
	}
	if err != nil {
		return err
	}
	r.publish()
	return nil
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
