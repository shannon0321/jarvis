package node

import (
	"context"
	"encoding/json"
	"time"

	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/node/turnblock"
	"github.com/shannon0321/jarvis/server/internal/prefixobs"
)

// turnContext adds recovery, rule notices, the board and view errors to the next message.
// The delivery callback clears the recovery checkpoint and acknowledges receipts once the message is on its way.
func (n *Node) turnContext(id string, c contextAnswer) (block string, commit func()) {
	// The answer may have been prefetched before idle-aware compaction completed.
	if st, ok := n.state.Get(id); ok && st.RecoveryPending != "" && c.requested && st.RecoveryPending != c.requestedRecoveryID && n.peer != nil {
		c = n.assistantContext(id, c.askedFor()...)
	}
	st, _ := n.state.Get(id)
	if c.RecoveryID == "" || st.RecoveryPending != c.RecoveryID {
		c.Recovery, c.RecoveryID = "", ""
	}
	return turnblock.Join(c.Recovery, c.RuleNotice, c.Board, c.ViewErrors), func() { // their receipts are acked below
		if c.RecoveryID != "" && c.Recovery != "" {
			n.prefixObserver().Recovery(id, c.RecoveryID, len(c.Recovery))
		}
		n.state.Update(id, func(v *sessions.Record) bool {
			changed := false
			if c.RecoveryID != "" && v.RecoveryPending == c.RecoveryID { // with no text: nothing was owed
				v.RecoveryPending = ""
				changed = true
			}
			if !v.AwaitingFirstMessage {
				return changed
			}
			v.AwaitingFirstMessage = false
			return true
		})
		if len(c.Receipts) > 0 {
			n.ackViewErrors(id, c.Receipts)
		}
	}
}

// contextCompacted records the next recovery checkpoint and clears temporary model switches.
func (n *Node) contextCompacted(id string) {
	n.recordCompactionCheckpoint(id)
	n.clearCompactionModelState(id)
}

func (n *Node) recordCompactionCheckpoint(id string) {
	n.state.Update(id, func(v *sessions.Record) bool {
		if v.RecoveryHookPending {
			v.RecoveryHookPending = false
			return true
		}
		v.RecoveryPending = identity.NewUUID()
		return true
	})
}

func (n *Node) clearCompactionModelState(id string) {
	n.forgetFallback(id)     // the refused turns are summarized away: its own model again (#3788)
	n.clearModelRecovery(id) // the temporary switch ended with the refused turns (#7824)
}

func (n *Node) prefixObserver() *prefixobs.Recorder {
	n.prefixOnce.Do(func() { n.prefix = prefixobs.New(time.Now, n.logf) })
	return n.prefix
}

// contextAnswer is the hub's assistant.context answer (assistantwire.ContextResult).
type contextAnswer struct {
	// Local request provenance: intentionally empty guest/public input must never trigger a context fetch.
	requested           bool
	requestedRecoveryID string
	asked               *bool           // the supervision flag the request carried (nil: none)
	RecoveryID          string          `json:"recovery_id,omitempty"`
	Recovery            string          `json:"recovery,omitempty"`
	CompactInstructions string          `json:"compact_instructions,omitempty"`
	RuleNotice          string          `json:"rule_notice,omitempty"`
	Board               string          `json:"board,omitempty"` // Main's board of open work (nodeproto.MainBoard)
	Text                string          `json:"text"`            // ignored when talking to an older manager
	ViewErrors          string          `json:"view_errors"`
	Receipts            json.RawMessage `json:"view_error_receipts"`
}

// askedFor is the supervision flag the request carried, as assistantContext takes it.
func (c contextAnswer) askedFor() []bool {
	if c.asked == nil {
		return nil
	}
	return []bool{*c.asked}
}

// assistantContext asks the hub for recovery, compaction instructions and any one-off notices for a message.
//
// supervision, when given, says whether the message it is for is the manager's own supervision message: the hub then
// treats only that message's call as one (an older hub ignores it).
func (n *Node) assistantContext(id string, supervision ...bool) contextAnswer {
	if n.peer == nil {
		return contextAnswer{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	st, _ := n.state.Get(id)
	var asked *bool
	if len(supervision) > 0 {
		asked = &supervision[0]
	}
	res := contextAnswer{requested: true, requestedRecoveryID: st.RecoveryPending, asked: asked}
	params := map[string]any{"session_id": id, "recovery_id": st.RecoveryPending}
	if asked != nil {
		params["supervision"] = *asked
	}
	if err := n.peer.Call(ctx, "assistant.context", params, &res); err != nil {
		n.logger.Printf("assistant context: %v", err)
		return contextAnswer{requested: true, requestedRecoveryID: st.RecoveryPending, asked: asked}
	}
	if res.CompactInstructions != "" {
		n.state.Update(id, func(v *sessions.Record) bool {
			if v.CompactInstructions == res.CompactInstructions {
				return false
			}
			v.CompactInstructions = res.CompactInstructions
			return true
		})
	}
	if string(res.Receipts) == "null" {
		res.Receipts = nil
	}
	return res
}

// ackViewErrors tells the hub the message carrying the receipted notices was delivered. The hub scopes it to
// this machine; a lost ack only means they are told again with the next message.
func (n *Node) ackViewErrors(id string, receipts json.RawMessage) {
	if n.peer == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := n.peer.Call(ctx, "assistant.context", map[string]any{"session_id": id, "ack": receipts}, nil); err != nil {
		n.logger.Printf("assistant view errors ack: %v", err)
	}
}
