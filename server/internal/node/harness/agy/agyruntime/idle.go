package agyruntime

import (
	"time"

	"github.com/shannon0321/jarvis/server/internal/idlereap"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// IdleTTL is the TTL the node's environment sets for idle servers (idlereap.EnvTTL), idlereap.DefaultTTL when it
// sets none.
func IdleTTL(getenv func(string) string) time.Duration { return idlereap.TTL(getenv(idlereap.EnvTTL)) }

// reapIdle stops the servers of sessions that have been idle for RuntimeConfig.IdleTTL (idlereap), and returns
// their session IDs. Only the process goes: the session's row, transcript and conversation stay as they are, nothing
// is published, and the next input starts a server that resumes the conversation (attach). It returns once each
// stopped server has exited.
func (r *Runtime) reapIdle(now time.Time) []string {
	ttl := r.cfg.IdleTTL
	if ttl <= 0 {
		return nil
	}
	r.mu.Lock()
	var candidates []*native
	for id, n := range r.natives {
		if r.reapableLocked(id, n, now, ttl) {
			candidates = append(candidates, n)
		}
	}
	r.mu.Unlock()
	var reaped []*native
	for _, n := range candidates {
		if !hasNativeStore(r.dataFor(n.conversation), n.conversation) {
			continue // a conversation the CLI has not stored cannot be resumed: a new server would open another one
		}
		// Under the session's attach lock, so no input takes the server between the check and its removal: one that
		// comes now waits, finds no server and starts a new one.
		unlock := r.lockAttach(n.id)
		r.mu.Lock()
		reapable := r.natives[n.id] == n && r.reapableLocked(n.id, n, now, ttl)
		if reapable {
			// Marked under the lock that proved it idle: when it exits, after a message may have started another
			// server for the session, its watchNative leaves that server's work and cards alone.
			n.reaped = true
			delete(r.natives, n.id)
			reaped = append(reaped, n)
		}
		r.mu.Unlock()
		unlock()
	}
	ids := make([]string, 0, len(reaped))
	for _, n := range reaped {
		ids = append(ids, n.id)
		if r.cfg.Logf != nil {
			r.cfg.Logf("agy: stopping the server of %s, idle since %s", n.id, n.used.Since().UTC().Format(time.RFC3339))
		}
	}
	// Closing the connection stops the server: the end of its input, then SIGTERM and SIGKILL to its process group
	// after bounded waits, and its exit is waited for (agyhost).
	idlereap.StopAll(reaped, func(n *native) { _ = n.conn.Close() })
	return ids
}

// reapableLocked: the session's server n has been idle for ttl and nothing of the session needs it now. r.mu is held.
func (r *Runtime) reapableLocked(id string, n *native, now time.Time, ttl time.Duration) bool {
	s, ok := r.sessions[id]
	if !ok {
		return false
	}
	if s.Main && s.ReleaseMinutes > 0 {
		ttl = time.Duration(s.ReleaseMinutes) * time.Minute
	} else if s.Main || s.Assistant {
		return false
	}
	if !n.alive() || !n.used.Idle(now, ttl) || s.Conversation == "" || n.conversation != s.Conversation {
		return false
	}
	return r.quietLocked(id, s)
}

// quietLocked: nothing of session s runs or waits: no turn, input, start, background work, card or live call. r.mu is
// held.
func (r *Runtime) quietLocked(id string, s row) bool {
	return r.quietBlockerLocked(id, s, nil) == ""
}

func (r *Runtime) quietBlockerLocked(id string, s row, own *turnRPC) string {
	switch {
	case r.setup[id] != nil || s.Starting:
		return "session setup"
	case running(s) && !s.hasInput(), len(r.turns[id]) != 0, r.wakes[id] != nil:
		return "turn"
	case r.pending[id] != own:
		return "pending input"
	case s.BackgroundWorking || len(s.Background) != 0:
		return "background command"
	case s.Facets != nil && len(s.Facets.Timers) != 0:
		return "scheduled timer"
	case hasRuntimeWork(s):
		return "subagent"
	case s.Compaction != nil && s.Compaction.State == proto.CompactionRunning:
		return "compaction"
	}
	if work := r.live[id]; work != nil {
		if len(work.children) != 0 {
			return "subagent"
		}
		for _, call := range work.calls {
			// The row owns armed timers. Terminal calls can remain for their late output.
			if call.timer == "" && call.status != acp.ToolCompleted && call.status != acp.ToolFailed {
				return "tool call"
			}
		}
	}
	for _, open := range r.cards {
		if open.card.SessionID == id {
			return "open question or approval"
		}
	}
	if n := r.natives[id]; n != nil {
		n.mu.Lock()
		defer n.mu.Unlock()
		// Only an orphaned cursor needs extra evidence of native silence.
		if n.forking != 0 || s.hasInput() && !n.used.Idle(time.Now(), wakeQuiet) {
			return "native fork or unresolved input"
		}
	}
	return ""
}

// A cursor left by an earlier completion can block automatic input even
// when no handover is due. Include warm main conversations in this check.
func (r *Runtime) settleQuietInputs() {
	r.mu.Lock()
	changed := false
	for id, s := range r.sessions {
		if s.hasInput() && r.quietLocked(id, s) {
			s.clearForeground()
			r.sessions[id] = s
			changed = true
		}
	}
	var err error
	if changed {
		err = r.saveInventoryLocked()
	}
	r.mu.Unlock()
	if err != nil && r.cfg.Logf != nil {
		r.cfg.Logf("agy: save settled inputs: %v", err)
	}
	if changed {
		r.publish()
	}
}
