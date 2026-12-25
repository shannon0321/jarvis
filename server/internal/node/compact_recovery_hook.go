package node

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
)

// compactRecoveryHookOutput is consumed only after its socket reply is written. A hook that cannot reach the
// manager within the start budget leaves recovery pending for the next platform input.
type compactRecoveryHookOutput struct {
	HookSpecificOutput  map[string]any `json:"hookSpecificOutput"`
	session, checkpoint string
}

func (n *Node) compactRecoveryStart(parent context.Context, req sockRequest, in hookInput) *compactRecoveryHookOutput {
	if req.ReportOnly || in.HookEventName != "SessionStart" || in.Source != "compact" || in.AgentID != "" || in.SessionID == "" || n.peer == nil || !n.isAssistantSession(in.SessionID) {
		return nil
	}
	st, ok := n.state.Get(in.SessionID)
	if !ok || st.Guest != nil || st.GuestKind != "" {
		return nil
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
