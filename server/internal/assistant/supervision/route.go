package supervision

import (
	"cmp"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// IsAssistantSession reports whether c is a top-level assistant conversation row.
func IsAssistantSession(c proto.Session) bool { return c.Assistant && !c.IsSubagent }

// IsRuntimeAssistantSession reports whether c is a top-level runtime-hosted assistant conversation row.
func IsRuntimeAssistantSession(c proto.Session) bool {
	return c.Assistant && c.SourceKind == proto.SourceRuntime && !c.IsSubagent
}

// OwnsTodo reports whether conversation self opened and supervises (or sits above) a task.
func OwnsTodo(self, origin, supervisor, above string) bool {
	return self != "" && origin == self && (supervisor == self || above == self)
}

// AssignedToConversation also recognizes older ledger entries that used the
// review attribution prefix for a conversation's supervisor ID.
func AssignedToConversation(supervisor, conversation string) bool {
	return conversation != "" && (supervisor == conversation || supervisor == "supervisor:"+conversation)
}

// SessionListMissingAssistant reports whether list already contains assistant sessions
// and either omits id or lists id as a non-assistant / subagent session.
func SessionListMissingAssistant(list []proto.Session, id string) bool {
	hasAssistant := false
	for _, c := range list {
		if c.SessionID == id {
			return !IsAssistantSession(c)
		}
		hasAssistant = hasAssistant || c.Assistant
	}
	return hasAssistant
}

// ConversationRoute describes the inputs needed to pick the supervising conversation for a signal.
type ConversationRoute struct {
	Kind                    string
	SignalTo                string
	Main                    string
	SupervisorUp            bool
	HasTodo                 bool
	TodoOrigin              string
	TodoSupervisor          string
	TodoSupervisorSource    string
	MemberOrAgentSupervised bool
	Recheck                 bool
	PreferAssigned          bool
	UseLegacyOrigin         bool
	ConversationAbove       func() string
	OwningLive              func(string) bool
	CloseoutOwner           func(string) bool
	DeletedOrMissing        func(string) bool
	Available               func(string) bool
	Dispatcher              func() string
	IsLeaderRef             func(string) bool
}

// ResolveNewTaskSupervisor assigns the initial supervisor conversation for a task created by self.
// Live non-main conversations own the tasks they create unless a request's Supervisor Agent adopts them
// or the conversation reports quietly instead of supervising.
func ResolveNewTaskSupervisor(self, main, requestSup string, selfLive, isReporter bool) (supervisor, source string) {
	if requestSup != "" {
		return requestSup, ""
	}
	if isReporter {
		return "", ""
	}
	if self != "" && self != main && selfLive {
		return self, "plan"
	}
	if main != "" {
		return main, ""
	}
	return "", ""
}

// ResolveCloseoutTarget routes closeout and escalation notices back to a live self-owning
// scheduled conversation when it owns the task; every other task routes strictly to main
// (returning "" to wait when main is unset).
func ResolveCloseoutTarget(above, main string, selfOwning, unavailable func(string) bool) string {
	if above != "" && above != main && selfOwning != nil && selfOwning(above) && (unavailable == nil || !unavailable(above)) {
		return above
	}
	return main
}

// ResolveDigestTarget selects the supervising conversation for a digest signal before delivery checks.
func ResolveDigestTarget(in ConversationRoute) string {
	fallback := func(id string) string {
		if id != "" && id != in.Main && in.DeletedOrMissing != nil && in.DeletedOrMissing(id) {
			return in.Main
		}
		return id
	}
	if in.Kind == MainCloseout {
		above := ""
		if in.ConversationAbove != nil {
			above = in.ConversationAbove()
		}
		return ResolveCloseoutTarget(above, in.Main, in.CloseoutOwner, in.DeletedOrMissing)
	}
	if in.SupervisorUp {
		if in.SignalTo == "" {
			return ""
		}
		return fallback(in.SignalTo)
	}
	assigned := in.HasTodo && in.TodoSupervisor != "" && in.TodoSupervisorSource != ""
	if assigned && (in.Recheck || in.PreferAssigned) {
		target := cmp.Or(in.TodoSupervisor, in.Main)
		if in.MemberOrAgentSupervised && in.ConversationAbove != nil {
			target = in.ConversationAbove()
		}
		return fallback(target)
	}
	if in.SignalTo != "" {
		return fallback(in.SignalTo)
	}
	if in.Recheck {
		if !in.HasTodo {
			return in.Main
		}
		lead := in.TodoSupervisor
		if lead == "" || lead == in.Main {
			return in.Main
		}
		return fallback(lead)
	}
	if in.HasTodo && in.UseLegacyOrigin {
		sup := cmp.Or(in.TodoSupervisor, in.Main)
		if sup == in.TodoOrigin && sup != "" && sup != in.Main && in.OwningLive != nil && in.OwningLive(sup) {
			return sup
		}
		if in.TodoSupervisor == "" && in.TodoOrigin != "" && in.TodoOrigin != in.Main && in.OwningLive != nil && in.OwningLive(in.TodoOrigin) {
			return in.TodoOrigin
		}
	}
	return in.Main
}

// ResolveRouteTarget resolves the final delivery conversation for a digest signal, falling back to
// main when an owning conversation is deleted or missing on its host while keeping transient queues intact.
func ResolveRouteTarget(in ConversationRoute) string {
	to := ResolveDigestTarget(in)
	if in.Kind == MainCloseout || in.SupervisorUp {
		return to
	}
	if in.HasTodo && in.IsLeaderRef != nil && in.IsLeaderRef(to) && in.ConversationAbove != nil {
		to = in.ConversationAbove()
	}
	assigned := in.HasTodo && in.TodoSupervisor != "" && in.TodoSupervisorSource != ""
	if assigned && (to == in.TodoSupervisor || to == "") {
		if to != "" && to != in.Main && in.DeletedOrMissing != nil && in.DeletedOrMissing(to) {
			return in.Main
		}
		return to
	}
	if to != in.Main && in.Available != nil && !in.Available(to) {
		to = in.Main
	}
	if to == "" && in.Dispatcher != nil {
		to = in.Dispatcher()
	}
	return to
}
