package node

import (
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// creationResult covers synchronous terminal, async registration, launcher
// runtimes and engine runtimes. Resume never establishes new ownership.
func (n *Node) creationResult(s *proto.Session, err error, resume, creation, incarnation string, spaces ...*taskSpace) (any, error) {
	if err == nil && s != nil && !s.Starting && s.PaneID != "" && !s.Assistant {
		n.recordRunning(s.SessionID)
	}
	out := map[string]any{"session": s}
	if len(spaces) > 0 {
		withTaskSpaceReply(out, spaces[0])
	}
	if err != nil || s == nil || resume != "" || creation == "" || incarnation == "" {
		return out, err
	}
	state, ok := n.state.Get(s.SessionID)
	if ok && state.CreationID != "" && (state.CreationID != creation || state.Incarnation != incarnation) {
		return out, err
	}
	if !ok {
		state = sessions.Record{Launcher: s.Launcher, Cwd: s.Cwd, StartedAt: time.Now().UTC()}
	}
	state.CreationID, state.Incarnation = creation, incarnation
	n.state.Put(s.SessionID, state)
	out["creation_id"], out["incarnation"] = creation, incarnation
	return out, nil
}
