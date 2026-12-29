package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// A new running observation invalidates the previous stopped-session capability.
func (n *Node) observedRunning(id string) {
	release, ok := n.recovery.tryLock(id)
	if !ok {
		return // Never clear a user stop while its close/quit is still in progress.
	}
	defer release()
	n.recordRunning(id)
}

func (n *Node) recordRunning(id string) { n.state.RecordRunning(id) }

// ranAtEvery: how often a running Agent's RanAt is written; restartWindow: how long before this node started an Agent
// may last have been seen running for its end to count as the restart's (markInterrupted). A quick restart or upgrade
// falls inside it; a machine that was off for longer leaves the cause unknown.
const (
	ranAtEvery    = sessions.RunningWriteInterval
	restartWindow = 2 * ranAtEvery
)

// state.put is one-way. Verify the cause before closing or consuming a stopped
// capability: a failed save must not revive old recovery permission after a restart.
func (n *Node) saveStopCause(ctx context.Context, id string, cause proto.StopCause) error {
	n.state.Stopped(id, cause)
	want, known := n.state.Get(id)
	if !known || n.peer == nil {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var saved struct {
		Sessions map[string]sessions.Record `json:"sessions"`
	}
	err := n.peer.Call(cctx, "state.load", map[string]any{}, &saved)
	got, ok := saved.Sessions[id]
	if err != nil || !ok || got.StopCause != cause || got.StopCauseAt != want.StopCauseAt {
		return refusal("stop_not_saved", "The stop state could not be saved. Nothing was started, stopped or closed; try again.", nil)
	}
	return nil
}

func (n *Node) stopCause(id string) proto.StopCause {
	st, _ := n.state.Get(id)
	return st.StopCause
}

// noteGatewayRunning keeps a live observation after a gateway error even inside recordRunning's five-minute
// write interval. A transcript found only after its terminal disappeared is not evidence of a non-user stop.
func (n *Node) noteGatewayRunning(s *proto.Session) {
	kind, _ := transcript.GatewayErrorKind(s.TurnError, s.UpdatedAt)
	if kind == "" || (s.TurnErrorKind != "" && s.TurnErrorKind != kind) || s.UpdatedAt.IsZero() || s.UpdatedAt.After(time.Now()) {
		return
	}
	release, ok := n.recovery.tryLock(s.SessionID)
	if !ok {
		return
	}
	defer release()
	n.state.Update(s.SessionID, func(st *sessions.Record) bool {
		if st.StopCause != proto.StopUnknown || st.Pane == "" || st.Pane != s.PaneID ||
			s.UpdatedAt.UnixNano() <= st.StopCauseAt || st.RanAt >= s.UpdatedAt.Unix() {
			return false
		}
		st.RanAt = time.Now().Unix()
		return true
	})
}

// noteGatewayStop requires both a live observation after the recognized error and the original, retained Persona
// terminal. An explicit stop, a closed pane, unobserved history or a consumed resume cannot grant recovery.
func (n *Node) noteGatewayStop(s *proto.Session) {
	kind, _ := transcript.GatewayErrorKind(s.TurnError, s.UpdatedAt)
	if s.TurnErrorKind != "" && s.TurnErrorKind != kind {
		return // Structured authentication/model failures are never gateway recovery permission.
	}
	var cause proto.StopCause
	switch kind {
	case proto.TurnErrorUsageLimit:
		cause = proto.StopUsageLimit
	case proto.TurnErrorTransient:
		cause = proto.StopTransientError
	default:
		return
	}
	release, ok := n.recovery.tryLock(s.SessionID)
	if !ok {
		return
	}
	defer release()
	if _, live := n.agent(s.SessionID); live {
		return
	}
	pane, kept := n.keptPane(s.SessionID)
	if !kept {
		return
	}
	n.state.Update(s.SessionID, func(st *sessions.Record) bool {
		if st.StopCause != proto.StopUnknown || s.UpdatedAt.IsZero() || s.UpdatedAt.UnixNano() <= st.StopCauseAt ||
			st.Pane != pane.PaneID || st.RanAt <= 0 || st.RanAt < s.UpdatedAt.Unix() {
			return false
		}
		st.StopCause, st.StopCauseAt = cause, max(time.Now().UnixNano(), st.StopCauseAt+1)
		return true
	})
}

// delegatedResumeSettle: how long after a resume of a session consumed its stop (or anything else recorded an
// unknown one) the main conversation's delegated resume of it is refused. A start that ended uncertain (a line typed
// into a shell, a slow Claude) may still bring the Agent up, and a second start must not run it twice (#8214).
const delegatedResumeSettle = 5 * time.Minute

// Called again under the session's recovery lock: a cached assistant row must not
// undo a user close that happened after that row was listed. delegated: the main conversation's resume for the
// owner (session.start resume_delegated), which also takes an Agent that ended without an owner's Stop (exit, unknown;
// proto.StopCause.AllowsDelegatedResume), never an owner's Stop.
func (n *Node) supervisorResumeAllowed(id, mode, launcher string, delegated bool) error {
	st, _ := n.state.Get(id)
	cause := st.StopCause
	allowed := cause.AllowsSupervisorResume()
	resumable := n.resumable(id)
	if !allowed && delegated && cause.AllowsDelegatedResume() && resumable {
		if at := time.Unix(0, st.StopCauseAt); cause == proto.StopUnknown && st.StopCauseAt > 0 && time.Since(at) < delegatedResumeSettle {
			return refusal("resume_not_allowed", fmt.Sprintf("A start of this session began at %s and may still bring it up; "+
				"check it, and resume it again after %s.", at.UTC().Format(time.RFC3339), at.Add(delegatedResumeSettle).UTC().Format(time.RFC3339)), nil)
		}
		allowed = true
	}
	if !resumable || !allowed {
		if delegated {
			return refusal("resume_not_allowed", fmt.Sprintf("Resume for the owner is refused: stop cause is %s. Use the owner's Resume.", cause), nil)
		}
		return refusal("resume_not_allowed", fmt.Sprintf("Supervisor resume is refused: stop cause is %s. Use the owner's Resume.", cause), nil)
	}
	if mode != "" || launcher != "" {
		return refusal("resume_not_allowed", "Supervisor resume must keep the session's original launcher and permission mode.", nil)
	}
	if _, live := n.agent(id); live {
		return refusal("resume_not_allowed", "The session is running again; refresh it before sending.", nil)
	}
	if cause == proto.StopUsageLimit || cause == proto.StopTransientError {
		st, _ := n.state.Get(id)
		pane, kept := n.keptPane(id)
		if !kept || st.Pane != pane.PaneID {
			return refusal("resume_not_allowed", "The original terminal was closed or changed; use the owner's Resume.", nil)
		}
	}
	return nil
}

// resumable: this node can resume session id's own conversation: a Claude or Codex id, an Antigravity conversation it
// recorded, or a session of a runtime that resumes its existing conversations.
func (n *Node) resumable(id string) bool {
	driver, _, _ := n.runtimes.belongs(id)
	return n.resumableWithDriver(id, driver)
}

func (n *Node) resumableWithDriver(id string, driver *runtimeConn) bool {
	return validID(id) || n.agyResumeIdentity(id) != "" || driver != nil && driver.toolPreparation().ResumeExisting
}

// saveRuntimeStop saves the owner's Stop of a runtime's session (saveStopCause). A structured companion's session has
// no start record of its own: its record is made from its row, as a launcher switch makes one (launcher_switch.go).
// Another runtime's session that has none keeps none: this node never resumes those on its own.
func (n *Node) saveRuntimeStop(ctx context.Context, h *runtimeConn, id string) error {
	if _, recorded := n.state.Get(id); !recorded {
		row, owner, listed := n.runtimes.rowOf(id)
		if !listed || owner != h || h.builtin == "" || h.builtin == agyRuntimeID || !h.toolPreparation().ResumeExisting {
			return nil
		}
		n.state.Put(id, runtimeSwitchState(row))
	}
	return n.saveStopCause(ctx, id, proto.StopUser)
}

// startFailedForSure: a start's error says nothing of it ran (a refusal with delivered none) and no tab was kept for
// it (withKeptTab). Any other failure (a line typed into a shell, a stalled agent, an unanswered call) may still bring
// the Agent up, and a second resume must not start it twice: those stay unknown (#8214).
func startFailedForSure(err error) bool {
	var re *rpc.Error
	if !errors.As(err, &re) || deliveredOf(re) != deliveredNone {
		return false
	}
	if len(re.Data) > 0 {
		var d struct {
			Pane      string `json:"pane"`
			KeptUntil string `json:"kept_until"`
		}
		if json.Unmarshal(re.Data, &d) == nil && (d.Pane != "" || d.KeptUntil != "") {
			return false
		}
	}
	return true
}

// noteResumeFailed records the assistant's resume of session id that ended in err with the Agent not running as
// resume_failed: stopped by Persona's own step, which the assistant may try again, never unknown (#11441). Nothing
// when the resume went (err nil) or the Agent runs after all.
func (n *Node) noteResumeFailed(id string, err error) {
	if err == nil || !startFailedForSure(err) {
		return // an uncertain start may still bring it up: a second resume must not start it twice (unknown, #8214)
	}
	if _, live := n.agent(id); live {
		return
	}
	n.state.Stopped(id, proto.StopResumeFailed)
	n.logf("session %s: the assistant's resume failed: %v", short(id), err)
}
