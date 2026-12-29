package node

import (
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A runtime that runs Codex itself (Paseo) has sessions whose conversation is a Codex thread
// with a rollout on this machine. The node finds that rollout on its own too and listed it a second time, as Codex
// history: the same conversation under another id, read-only, with the thread's own subagents under it (#4495). The
// runtime's row names the thread (runtime.sessions' codex_thread: the thread id) and the node lists the conversation
// once, as the runtime's session: the thread's history row is not listed, and its subagents hang off that session
// (codexSessionsIn). A thread another program has taken up since (a shared app-server has it loaded, the Codex App
// runs it) while the runtime's session is not running is that program's too: its own row is listed beside the
// session's, and a message from the phone goes where the thread is open. A thread is matched by its id, in whichever
// Codex home its rollout is. Not for a daemon's sessions: their threads are not on this machine.

// setCodexThreads replaces the Codex threads this runtime's sessions are (nil: none).
func (h *runtimeConn) setCodexThreads(m map[string]string) {
	h.mu.Lock()
	h.codexThreads = m
	h.mu.Unlock()
}

// codexClaim is the runtime session a Codex thread is listed as, and whether that session runs (is not offline).
type codexClaim struct {
	session string
	live    bool
	updated time.Time
}

type runtimeThreads map[string]codexClaim

// claim keeps the live session, then the most recent, then the lower id.
func (threads *runtimeThreads) claim(thread string, s *proto.Session) {
	if thread == "" {
		return
	}
	if *threads == nil {
		*threads = make(runtimeThreads)
	}
	c := codexClaim{session: s.SessionID, live: s.Status != proto.StatusOffline, updated: s.UpdatedAt}
	if p, ok := (*threads)[thread]; !ok || codex.PreferThreadClaim(c.session, c.live, c.updated, p.session, p.live, p.updated) {
		(*threads)[thread] = c
	}
}

// codexThreads resolves claims outside a session list build.
func (b *runtimeRegistry) codexThreads() runtimeThreads {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var threads runtimeThreads
	b.walkOwnersLocked(func(h *runtimeConn, s *proto.Session) {
		threads.claim(h.codexThreads[s.SessionID], s)
	})
	return threads
}

// managedCodexCaller is the live built-in Codex session that owns a thread.
// Unlike list projection, caller attribution refuses two live claimants.
func (b *runtimeRegistry) managedCodexCaller(thread string) (string, bool) {
	if b == nil {
		return "", false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var found string
	for _, h := range b.conns {
		h.mu.Lock()
		if h.builtin != "codex" {
			h.mu.Unlock()
			continue
		}
		for i := range h.sessions {
			row := &h.sessions[i]
			if row.SourceThreadID != thread || b.owner[row.SessionID] != h || row.Archived ||
				row.IsSubagent || row.Status == proto.StatusOffline || row.Status == proto.StatusInterrupted {
				continue
			}
			if found != "" {
				h.mu.Unlock()
				return "", true
			}
			found = row.SessionID
		}
		h.mu.Unlock()
	}
	return found, found != ""
}
