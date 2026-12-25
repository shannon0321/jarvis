package inbox

import (
	"context"
	"fmt"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

const (
	ForwardSent     = "forwarded"
	ForwardQueued   = "queued"
	ForwardResumed  = "resumed"
	ForwardFallback = "fallback"
	ForwardFailed   = "failed"
)

// ForwardAgent binds the node transport and resume permission to one task conversation.
type ForwardAgent interface {
	Session() proto.Session
	Resume(ctx context.Context, url, envelope, clientID string) ForwardAttempt
	Send(ctx context.Context, envelope, clientID string) ForwardAttempt
}

type ForwardAttempt struct {
	Err       error
	Uncertain bool
}

type ForwardDeliveryTarget interface {
	BoundAgent(context.Context) (ForwardAgent, string)
	PendingAgent(ctx context.Context, machineID, sessionID string) (ForwardAgent, string)
	Fallback(ctx context.Context, url, envelope, reason string) ForwardDelivery
}

func DeliverForward(ctx context.Context, target ForwardDeliveryTarget, itemID, taskID, last, url, envelope string, pending *ForwardReceipt) ForwardDelivery {
	clientID := ClientID("inbox-todo-forward\n" + itemID + "\n" + taskID + "\n" + last)
	if pending != nil && pending.ClientMsgID != "" {
		clientID = pending.ClientMsgID
	}
	if pending != nil && pending.MachineID != "" && pending.SessionID != "" {
		return retryForward(ctx, target, *pending, url, envelope, clientID)
	}

	agent, reason := target.BoundAgent(ctx)
	if agent == nil {
		return target.Fallback(ctx, url, envelope, reason)
	}
	session := agent.Session()
	attempt, status, resumed := sendForward(ctx, agent, session, url, envelope, clientID)
	if attempt.Err == nil {
		return forwardDelivered(status, session, clientID)
	}
	reason = textfmt.Clip(textfmt.OneLine(attempt.Err.Error()), 240)
	if attempt.Uncertain {
		return uncertainForward(session.MachineID, session.SessionID, clientID, reason, resumed)
	}
	return target.Fallback(ctx, url, envelope, reason)
}

func retryForward(ctx context.Context, target ForwardDeliveryTarget, pending ForwardReceipt, url, envelope, clientID string) ForwardDelivery {
	agent, reason := target.PendingAgent(ctx, pending.MachineID, pending.SessionID)
	if agent != nil {
		session := agent.Session()
		if stoppedForwardSession(session) && !pending.WasResume {
			reason = fmt.Sprintf("session %s/%s stopped after uncertain send", pending.MachineID, textfmt.Short(pending.SessionID))
		} else {
			attempt, status, _ := sendForward(ctx, agent, session, url, envelope, clientID)
			if attempt.Err == nil {
				return forwardDelivered(status, session, clientID)
			}
			reason = attempt.Err.Error()
		}
	}
	return uncertainForward(pending.MachineID, pending.SessionID, clientID, textfmt.Clip(textfmt.OneLine(reason), 240), pending.WasResume)
}

func sendForward(ctx context.Context, agent ForwardAgent, session proto.Session, url, envelope, clientID string) (ForwardAttempt, string, bool) {
	if stoppedForwardSession(session) {
		return agent.Resume(ctx, url, envelope, clientID), ForwardResumed, true
	}
	sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
	defer cancel()
	status := ForwardSent
	if session.Status == proto.StatusWorking || session.State == proto.StateWorking {
		status = ForwardQueued
	}
	return agent.Send(sendCtx, envelope, clientID), status, false
}

func stoppedForwardSession(session proto.Session) bool {
	return session.Status == proto.StatusOffline || session.ReadOnlyReason == "stopped"
}

func forwardDelivered(status string, session proto.Session, clientID string) ForwardDelivery {
	return ForwardDelivery{Status: status, MachineID: session.MachineID, SessionID: session.SessionID, ClientMsgID: clientID, CommitLedger: true}
}

func uncertainForward(machineID, sessionID, clientID, reason string, resumed bool) ForwardDelivery {
	return ForwardDelivery{Status: ForwardUncertain, MachineID: machineID, SessionID: sessionID, ClientMsgID: clientID,
		Reason: reason, WasResume: resumed, Uncertain: true}
}
