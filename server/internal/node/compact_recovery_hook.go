package node

import (
	"cmp"
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/node/sessiontools"
)

// compactRecoveryHookOutput is consumed only after its socket reply is written. A hook that cannot reach the
// manager within the start budget leaves recovery pending for the next platform input.
type compactRecoveryHookOutput struct {
	HookSpecificOutput  map[string]any `json:"hookSpecificOutput"`
	session, checkpoint string
	release             func() // managed hook's delivery lease, held until the socket write finishes
}

// compactHookSession resolves a rewind's native session ID through the runner's session ticket.
func (n *Node) compactHookSession(req sockRequest, in hookInput) string {
	if req.SessionToolTicket == "" || req.SessionID == in.SessionID {
		return in.SessionID
	}
	h := n.runtimes.ownerOf(req.SessionID)
	if h == nil || !h.compactionHook() {
		return in.SessionID
	}
	if expected, err := signRuntimeTools(h, req.SessionID); err == nil && sessiontools.Match(expected, req.SessionToolTicket) {
		return req.SessionID
	}
	return in.SessionID
}

func (n *Node) compactRecoveryStart(parent context.Context, req sockRequest, in hookInput) *compactRecoveryHookOutput {
	if req.ReportOnly || in.HookEventName != "SessionStart" || in.Source != "compact" || in.AgentID != "" || in.SessionID == "" || n.peer == nil {
		return nil
	}
	st, ok := n.state.Get(in.SessionID)
	if !ok || st.Guest != nil || st.GuestKind != "" {
		return nil
	}
	if !n.isAssistantSession(in.SessionID) {
		checkpoint := cmp.Or(st.RecoveryPending, identity.NewUUID())
		if h := n.runtimes.ownerOf(in.SessionID); h != nil && h.compactionHook() {
			// The runtime's completion consumes this claim instead of opening a second checkpoint.
			h.compactionRows.Lock()
			n.state.Update(in.SessionID, func(v *sessions.Record) bool {
				checkpoint = cmp.Or(v.RecoveryPending, checkpoint)
				v.RecoveryPending = checkpoint
				v.RecoveryHookPending = h.compactionRunning(in.SessionID)
				return true
			})
			h.compactionRows.Unlock()
		}
		text, settledID := n.supervisorRecovery(parent, in.SessionID, checkpoint)
		if text == "" {
			return nil
		}
		return &compactRecoveryHookOutput{HookSpecificOutput: map[string]any{"hookEventName": "SessionStart", "additionalContext": text}, session: in.SessionID, checkpoint: settledID}
	}
	if st.RecoveryPending == "" && st.RecoveryHookPending {
		return nil
	}
	if st.RecoveryPending == "" {
		n.state.Update(in.SessionID, func(v *sessions.Record) bool {
			if v.RecoveryPending != "" {
				return false
			}
			v.RecoveryPending = identity.NewUUID()
			// Claude can run SessionStart before its compact_boundary reaches the stream reader.
			v.RecoveryHookPending = true
			return true
		})
		st, _ = n.state.Get(in.SessionID)
	}
	ctx, cancel := context.WithTimeout(parent, 1500*time.Millisecond)
	defer cancel()
	var answer contextAnswer
	err := n.peer.Call(ctx, "assistant.context", map[string]any{"session_id": in.SessionID, "recovery_id": st.RecoveryPending, "recovery_only": true}, &answer)
	if err != nil || ctx.Err() != nil || answer.RecoveryID != st.RecoveryPending {
		return nil
	}
	if answer.Recovery == "" { // nothing is owed to it
		n.recoverySettled(in.SessionID, answer.RecoveryID)
		return nil
	}
	return &compactRecoveryHookOutput{HookSpecificOutput: map[string]any{"hookEventName": "SessionStart", "additionalContext": answer.Recovery}, session: in.SessionID, checkpoint: answer.RecoveryID}
}

// supervisorRecovery asks the manager for compaction recovery for a non-assistant session. Non-supervisor sessions
// receive an empty settled answer (Recovery == "" with matching RecoveryID) and settle immediately.
func (n *Node) supervisorRecovery(parent context.Context, id, checkpoint string) (text, settledID string) {
	if n.peer == nil || checkpoint == "" {
		return "", ""
	}
	ctx, cancel := context.WithTimeout(parent, 1500*time.Millisecond)
	defer cancel()
	var answer contextAnswer
	err := n.peer.Call(ctx, "assistant.context", map[string]any{"session_id": id, "recovery_id": checkpoint, "recovery_only": true}, &answer)
	if err != nil || ctx.Err() != nil || answer.RecoveryID != checkpoint {
		return "", ""
	}
	if answer.Recovery == "" {
		n.recoverySettled(id, answer.RecoveryID)
		return "", ""
	}
	return answer.Recovery, answer.RecoveryID
}

func (n *Node) compactRecoveryHookDelivered(out *compactRecoveryHookOutput) {
	text, _ := out.HookSpecificOutput["additionalContext"].(string)
	n.prefixObserver().Recovery(out.session, out.checkpoint, len(text))
	n.recoverySettled(out.session, out.checkpoint)
}

// recoverySettled: session is owed the recovery of checkpoint no more, unless a newer one took its place.
func (n *Node) recoverySettled(session, checkpoint string) {
	n.state.Update(session, func(v *sessions.Record) bool {
		if v.RecoveryPending != checkpoint {
			return false
		}
		v.RecoveryPending = ""
		return true
	})
}
