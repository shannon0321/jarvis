package node

import (
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// ModelRecoveryReason classifies the failure that moved a conversation off its configured model.
func ModelRecoveryReason(result string) string {
	t := strings.ToLower(strings.TrimSpace(result))
	switch {
	case assistantSafeguardsRefusal(result):
		return proto.ModelRecoveryReasonSafeguards
	case strings.Contains(t, "model_not_found") || strings.Contains(t, "model not found") ||
		strings.Contains(t, "model does not exist") || strings.Contains(t, "issue with the selected model"):
		return proto.ModelRecoveryReasonUnavailable
	case assistantServerError.MatchString(t):
		return proto.ModelRecoveryReasonServer
	case assistantRateLimit.MatchString(t) || strings.Contains(t, "rate limit") || strings.Contains(t, "rate_limit") ||
		strings.Contains(t, "too many requests"):
		if strings.Contains(t, "quota_exhausted") || strings.Contains(t, "quota usage limit") || strings.Contains(t, "usage limit") {
			return proto.ModelRecoveryReasonQuota
		}
		return proto.ModelRecoveryReasonRateLimit
	default:
		return proto.ModelRecoveryReasonServer
	}
}

// GatewayAvailableAgain shares the transcript parser used by worker usage-limit waits.
func GatewayAvailableAgain(text string, at time.Time) (time.Time, bool) {
	return transcript.GatewayAvailableAgain(text, at)
}

// recoveryProtected identifies the Main and supervisor conversations that keep the configured model.
// The manager marks them with IsMain or FollowsSetting.
func (n *Node) recoveryProtected(id string) bool {
	if n.state == nil {
		return false
	}
	st, ok := n.state.Get(id)
	return ok && (st.IsMain || st.FollowsSetting)
}

// modelRecovery reads the node-owned recovery marker, including records saved before an upgrade.
// Returned markers are immutable snapshots: copy one before changing any field.
func (n *Node) modelRecovery(id string) *proto.ModelRecovery {
	n.mu.Lock()
	r := n.recoveryMarks[id]
	n.mu.Unlock()
	if r != nil {
		return r
	}
	if st, ok := n.state.Get(id); ok && st.ModelRecovery != nil {
		return st.ModelRecovery
	}
	return nil
}

// modelRecoveryProbeFrom reads the concrete model from existing recovery markers.
func modelRecoveryProbeFrom(r *proto.ModelRecovery) string {
	if r == nil {
		return ""
	}
	if r.ProbeFrom != "" {
		return r.ProbeFrom
	}
	return r.From
}

// putModelRecovery stores the marker in memory and persists the session state so a node restart keeps it.
func (n *Node) putModelRecovery(id string, r *proto.ModelRecovery) {
	n.mu.Lock()
	n.putModelRecoveryLocked(id, r)
	n.mu.Unlock()
	n.persistModelRecovery(id)
}

// putModelRecoveryLocked updates only the in-memory marker. Caller must hold n.mu.
func (n *Node) putModelRecoveryLocked(id string, r *proto.ModelRecovery) {
	if r == nil {
		delete(n.recoveryMarks, id)
		return
	}
	if n.recoveryMarks == nil {
		n.recoveryMarks = map[string]*proto.ModelRecovery{}
	}
	n.recoveryMarks[id] = r
}

// persistModelRecovery copies the in-memory marker into just that field of the latest session record. The dedicated
// mutex keeps an older snapshot from persisting after a newer one. n.mu must not be held: it is taken only for the
// snapshot, before state.update takes the state lock and may notify over the peer.
func (n *Node) persistModelRecovery(id string) {
	n.recoveryPersistMu.Lock()
	defer n.recoveryPersistMu.Unlock()
	n.mu.Lock()
	r := n.recoveryMarks[id]
	n.mu.Unlock()
	n.state.Update(id, func(v *sessions.Record) bool {
		v.ModelRecovery = r
		return true
	})
}

// recordRecoveryExhausted marks that every model the chain could try failed: the turn ends on the failure card, which
// offers Retry with the cause and, when known, the reset time.
func (n *Node) recordRecoveryExhausted(id, reason string, resets *time.Time, tried []string) {
	if !n.recoveryProtected(id) {
		return
	}
	prev := n.modelRecovery(id)
	r := &proto.ModelRecovery{Reason: reason, At: time.Now().UTC(), Tried: append([]string{}, tried...), ChainExhausted: true}
	if prev != nil {
		r.From, r.ProbeFrom, r.To = prev.From, prev.ProbeFrom, prev.To
		r.Choice = prev.Choice
	}
	if resets != nil {
		r.ResetsAt = resets
	} else if prev != nil {
		r.ResetsAt = prev.ResetsAt
	}
	n.putModelRecovery(id, r)
	n.notifySessions()
}

// clearModelRecovery ends the marker once the configured model runs again, the conversation compacted its refused
// turns, or the owner picked another model.
func (n *Node) clearModelRecovery(id string) {
	if n.modelRecovery(id) == nil {
		return
	}
	n.putModelRecovery(id, nil)
	n.notifySessions()
}

// releaseModelRecovery clears every in-memory bookkeeping that would keep id off its configured model: the fallback
// hold, the sticky refusal window and the "unavailable" entry for the configured model. It takes n.mu itself, so it
// must not be called while n.mu is held; use releaseModelRecoveryLocked there.
func (n *Node) releaseModelRecovery(id, configured string) {
	n.mu.Lock()
	had := n.releaseModelRecoveryLocked(id, configured)
	n.mu.Unlock()
	if had {
		n.persistModelRecovery(id)
		n.notifySessions()
	}
}

// releaseModelRecoveryLocked does the n.mu-guarded half of a release and reports whether an in-memory or persisted
// marker was dropped. Caller must hold n.mu and must persist and notify only after releasing it (see
// releaseModelRecovery and clearAssistantRecovery, which already holds n.mu).
func (n *Node) releaseModelRecoveryLocked(id, configured string) (dropped bool) {
	marker := n.recoveryMarks[id]
	if marker == nil {
		st, ok := n.state.Get(id) // n.mu -> state.mu is the established order; a reconnect may have state only.
		if ok {
			marker = st.ModelRecovery
		}
	}
	delete(n.fallbacks, id)
	launcher := ""
	if marker != nil && marker.Choice != nil {
		launcher = marker.Choice.Launcher
	}
	if launcher == "" {
		if st, ok := n.state.Get(id); ok {
			launcher = st.Launcher
		}
	}
	probeFrom := modelRecoveryProbeFrom(marker)
	for k := range n.unavailable {
		l, model, ok := strings.Cut(k, "\x00")
		// Only this conversation's original launcher supplied the availability evidence. A same-named model on another
		// launcher, or on an unidentified one, keeps its own unavailable record.
		if !ok || l != launcher {
			continue
		}
		if model == configured || marker != nil && (model == marker.From || model == probeFrom) {
			delete(n.unavailable, k)
		}
	}
	if marker == nil {
		return false
	}
	n.putModelRecoveryLocked(id, nil)
	return true
}

// decorateModelRecovery projects the node-owned marker onto Session.model_fallback, the shape every shipped client
// already renders as "switched to X" with "back to the configured model" (#2528, #5202). The runtime's own
// ModelFallback always wins: it is first-hand evidence. An exhausted chain is projected too (RecoveryExhausted, no
// FallbackModel), so the failure card can name the cause and reset time; the clients' fallback card stays hidden for
// it because their gate needs a fallback model (#7824).
func (n *Node) decorateModelRecovery(s *proto.Session) {
	if s == nil || s.ModelFallback != nil {
		return // no marker to show, or the runtime's own refusal fallback is the stronger record
	}
	r := n.modelRecovery(s.SessionID)
	if r == nil {
		return
	}
	original := r.From
	if original == "" {
		original = "default" // every client suppresses a returning line with an empty original; keep the default visible
	}
	f := &proto.ModelRefusal{
		Subtype:           "model_refusal_fallback",
		OriginalModel:     original,
		Category:          r.Reason,
		Scope:             "session",
		Explanation:       ModelRecoveryExplanation(r.Reason),
		RecoveryReset:     r.ResetsAt,
		RecoveryExhausted: r.ChainExhausted,
		RecoveryReturning: r.Returning,
		RecoveryTried:     strings.Join(r.Tried, " → "),
	}
	if !r.ChainExhausted && r.To != "" && r.From != r.To {
		f.FallbackModel = r.To
	}
	if f.FallbackModel == "" && !r.ChainExhausted {
		return // nothing true to say yet
	}
	s.ModelFallback = f
}

// ModelRecoveryExplanation is the public, non-internal reason text for a recovery reason enum.
func ModelRecoveryExplanation(reason string) string {
	switch reason {
	case proto.ModelRecoveryReasonSafeguards:
		return "the model's safety classifier refused the request"
	case proto.ModelRecoveryReasonQuota:
		return "the account's quota was exhausted"
	case proto.ModelRecoveryReasonRateLimit:
		return "the model service was rate limited"
	case proto.ModelRecoveryReasonUnavailable:
		return "the model was not available on the gateway"
	default:
		return "the model service failed"
	}
}
