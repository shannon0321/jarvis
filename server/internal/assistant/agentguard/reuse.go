package agentguard

import (
	"fmt"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// StoppedSession: c is an agent that has stopped and is read-only (node stopped.go, #4754): its terminal engine keeps its
// conversation and terminal, and a message to it is refused (agent_stopped).
func StoppedSession(c proto.Session) bool {
	if c.SourceKind == "codex_history" {
		return c.Capabilities != nil && !c.Capabilities.Send && c.Capabilities.Read && c.Capabilities.Terminal && !c.IsSubagent
	}
	if c.Status != proto.StatusOffline && c.Status != proto.StatusInterrupted {
		return false
	}
	if c.SourceKind == "" {
		return c.Capabilities == nil || !c.Capabilities.Send
	}
	return false
}

func NaturalStop(cause proto.StopCause) bool {
	return cause == proto.StopTaskCompleted || cause == proto.StopIdle || cause == proto.StopExit
}

// EndedSession: c's Agent no longer runs (offline, or cut off by a restart: interrupted).
func EndedSession(c proto.Session) bool {
	return c.Status == proto.StatusOffline || c.Status == proto.StatusInterrupted || c.State == proto.StateOffline ||
		StoppedSession(c) || ExitedTerminal(c)
}

// ReuseHint says how follow-up work goes on with c in its own context, for agents_list; forOwner: the caller is the
// main conversation, which may also resume an Agent that ended without an owner's Stop (agent_resume.go). "" while it
// works, needs the user or asks the user: those come first.
func ReuseHint(c proto.Session, state string, forOwner bool) string {
	live := !EndedSession(c)
	switch {
	case c.Assistant, live && (state != proto.StateIdle && state != proto.StateUnread || c.AwaitsReply):
		return ""
	case ViewOnly(c): // agent_send refuses it, live or not
		return "view-only (start a new Agent for more work)"
	case live:
		return "agent_send (live: it goes on in its own context)"
	case !StoppedSession(c) && !ExitedTerminal(c):
		return "agent_send (its node starts it again)"
	}
	cause, nodeTakes := proto.StopUnknown, false
	if c.Capabilities != nil {
		cause, nodeTakes = c.Capabilities.StopCause, c.Capabilities.DelegatedResume
	}
	switch {
	case cause.AllowsSupervisorResume(), cause.AllowsDelegatedResume() && forOwner && nodeTakes:
		return fmt.Sprintf("agent_send resumes it (stop=%s)", cause)
	case cause == proto.StopUser:
		return "the owner's Resume only (stop=user: the owner stopped it)"
	case cause.AllowsDelegatedResume() && forOwner:
		return fmt.Sprintf("the owner's Resume (stop=%s; its computer's node does not offer agent_send to resume it)", cause)
	case cause.AllowsDelegatedResume():
		return fmt.Sprintf("the main conversation's agent_send, or the owner's Resume (stop=%s)", cause)
	}
	return fmt.Sprintf("the owner's Resume only (stop=%s)", cause)
}

// Sandbox describes the execution boundary that the Node can prove.
func Sandbox(c proto.Session) string {
	if c.Agent == "codex" {
		sandbox := ""
		if c.Capabilities != nil {
			sandbox = c.Capabilities.Sandbox
		}
		switch sandbox {
		case "read-only":
			sandbox = "readonly"
		case "danger-full-access":
			sandbox = "writable"
		case "":
			if c.PermissionMode == proto.ModeBypass {
				sandbox = "writable"
			} else {
				sandbox = "unknown"
			}
		}
		return sandbox
	}
	return ""
}

func CompactionReceipt(status, label, machine string) string {
	detail := "it will run /compact before reading the message."
	if status == proto.StatusWorking || status == proto.StatusBlocked {
		detail = "once the turn ends it is compacted with its own /compact and then reads the message."
	}
	return fmt.Sprintf("Queued for %s on %s: its context is nearly full, so %s", label, machine, detail)
}

// CanReuse reports whether an Agent at rest accepts work from this caller.
func CanReuse(c proto.Session, forOwner bool) bool {
	if !SessionVisible(c) || c.Assistant || c.IsSubagent || c.FoldedUnder() != "" || c.AwaitsReply || ArchiveBusy(c) || len(c.Queued) > 0 || ViewOnly(c) ||
		c.Capabilities != nil && c.Capabilities.StopCause == proto.StopUser {
		return false
	}
	if !StoppedSession(c) && !ExitedTerminal(c) {
		return true
	}
	caps := c.Capabilities
	return caps != nil && (caps.StopCause.AllowsSupervisorResume() ||
		forOwner && caps.DelegatedResume && caps.StopCause.AllowsDelegatedResume())
}
