package assistant

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/sessionwait"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Completion follows source ancestry and coordinator ownership, including retained worker rows.
// Claude's native subagents are carried in Subagents; independent child sessions
// from a runtime can carry the same explicit ancestry as Codex.
func completionChild(sess proto.Session) bool {
	return sess.IsSubagent || harnesspolicy.ChildOnly(&sess) || sess.ParentSessionID != "" || sess.ParentThreadID != "" ||
		(sess.RootSessionID != "" && sess.RootSessionID != sess.SessionID)
}

// Codex children are separate sessions, unlike Claude's embedded Subagents.
// Follow public, machine-scoped IDs, including nested children and missing
// intermediate parents whose source supplied the root. Raw thread IDs are not
// enough to join sessions: two Codex homes can contain the same raw ID.
func (s *Service) completionChildrenRunning(machine string, root proto.Session) bool {
	if completionChild(root) {
		return false
	}
	// Only the running children are copied out of the machine's list; of each row only its parent is kept, the last
	// row of an id counting (a parent no row names is "", as is one whose row has none).
	parentOf := map[string]string{}
	running, _ := s.nodeSessionsWhere(machine, func(sess *proto.Session) bool {
		if sess.ParentSessionID != "" {
			parentOf[sess.SessionID] = sess.ParentSessionID
		} else {
			delete(parentOf, sess.SessionID)
		}
		return sess.SessionID != root.SessionID && completionChild(*sess) &&
			(sess.Status == proto.StatusWorking || sess.Status == proto.StatusBlocked || backgroundRunning(*sess))
	})
	for _, child := range running {
		if child.RootSessionID == root.SessionID {
			return true
		}
		seen := map[string]bool{child.SessionID: true}
		for parent := child.ParentSessionID; parent != "" && !seen[parent]; parent = parentOf[parent] {
			if parent == root.SessionID {
				return true
			}
			seen[parent] = true
		}
	}
	return s.runningHelpersFor(machine, root.SessionID)
}

// runningHelpersFor reports whether any spawned helper (direct or nested) of machine/session on its open to-do is still
// running or waiting on a one-shot timer. Such a helper answers to its asker, so the asker is not treated as stopped.
func (s *Service) runningHelpersFor(machine, sid string) bool {
	if sid == "" {
		return false
	}
	canon := s.canonical(machine)
	t, ok := s.openTodoOfAgent(canon, sid)
	if !ok {
		return false
	}
	now := time.Now()
	isBusy := func(row proto.Session) bool {
		return row.Starting || row.Status == proto.StatusWorking || row.Status == proto.StatusBlocked ||
			row.BackgroundWorking || backgroundRunning(row) || sessionwait.HasOneShotTimer(&row, now)
	}
	visited := map[[2]string]bool{{canon, sid}: true}
	queue := [][2]string{{canon, sid}}
	for len(queue) > 0 {
		parent := queue[0]
		queue = queue[1:]
		for _, a := range t.Agents {
			if !a.Active() || a.Source != "spawned" || a.Via == "" {
				continue
			}
			pm, ps, ok := strings.Cut(a.Via, "/")
			if !ok || ps != parent[1] || s.canonical(pm) != parent[0] {
				continue
			}
			child := [2]string{s.canonical(a.MachineID), a.SessionID}
			if visited[child] {
				continue
			}
			visited[child] = true
			queue = append(queue, child)
			if s.devs != nil {
				found, _ := s.nodeSessionsWhere(child[0], func(sess *proto.Session) bool {
					return sess.SessionID == child[1] && isBusy(*sess)
				})
				if len(found) > 0 {
					return true
				}
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			row, listed := s.session(ctx, child[0], child[1])
			cancel()
			if listed && isBusy(row) {
				return true
			}
		}
	}
	return false
}

// Codex has no Claude Stop signature. Its source transcript revision identifies
// an unchanged completion replayed after a status flap; a new turn advances it.
// Do not deduplicate by answer text: two real turns can have the same answer.
func (s *Service) finishedDuplicate(machine string, sess proto.Session) bool {
	if (sess.Agent != "codex" && !strings.HasPrefix(sess.SourceKind, "codex_")) || sess.Rev <= 0 {
		return s.stopDuplicate(machine, sess.SessionID)
	}
	k := [2]string{machine, sess.SessionID}
	sig := fmt.Sprintf("codex-rev:%d", sess.Rev)
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	if s.fleet.pushedSig[k] == sig {
		return true
	}
	if s.fleet.pushedSig == nil {
		s.fleet.pushedSig = map[[2]string]string{}
	}
	s.fleet.pushedSig[k] = sig
	return false
}

// stopDuplicate says whether the "finished" push about to go out repeats one already sent: the same reply (by the
// signature the node hashed from the Stop hook's last_assistant_message) with no prompt in between. That is the same
// completion seen twice, as when the status flaps working → done → working → done around one turn. A session without
// hooks, or a Stop without a reply, has no signature and is never held back. Otherwise it records the push. In
// memory: after a manager restart at worst one repeat gets through.
func (s *Service) stopDuplicate(machine, sid string) bool {
	k := [2]string{machine, sid}
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	sig := s.fleet.stopSig[k]
	if sig == "" {
		return false
	}
	if s.fleet.pushedSig[k] == sig {
		return true
	}
	if s.fleet.pushedSig == nil {
		s.fleet.pushedSig = map[[2]string]string{}
	}
	s.fleet.pushedSig[k] = sig
	return false
}
