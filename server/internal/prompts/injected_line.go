package prompts

import (
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"strings"
)

// InjectedLine is the one line the apps show for an injected message, in l (AGENTS/protocol/i18n.md). The message itself stays as
// the model read it; localized wakes carry a structured marker and legacy messages retain their template fallback.
// The line follows the viewer's language. ParseInjected supplies the canonical zh-Hans line.
func InjectedLine(l i18n.Lang, in *proto.Injected) string {
	if l == i18n.ZhHans {
		return in.Line
	}
	args := i18n.Args{"title": in.Title}
	switch in.Kind {
	case proto.InjectedTaskNotice:
		if in.State != "" {
			return i18n.T(l, "injected.task_"+in.State, args)
		}
	case proto.InjectedFollowup:
		switch in.State {
		case "wake":
			return i18n.T(l, "injected.wake", args)
		case "limit_continue":
			return i18n.T(l, "injected.limit_continue")
		case "once":
			return i18n.T(l, "injected.followup_due", args)
		case "daily", "interval":
			return i18n.T(l, "injected.routine_started", args)
		}
	case proto.InjectedSystem:
		switch in.State {
		case "decision":
			return i18n.T(l, "injected.decision_resolved")
		case "inbox":
			return i18n.T(l, "injected.inbox_update", args)
		case "ask_answered":
			return i18n.T(l, "injected.ask_answered", args)
		case "answer_again", "ask_expired", "ask_closed", "decision_clarification", "decision_resumed":
			return i18n.T(l, "injected."+in.State)
		}
		if in.State == "lost_tasks" {
			// the count is in the Chinese line: "node restarted, 3 background tasks stopped"
			n := 0
			for _, f := range strings.FieldsFunc(in.Line, func(r rune) bool { return r < '0' || r > '9' }) {
				for _, c := range f {
					n = n*10 + int(c-'0')
				}
				break
			}
			if n > 0 {
				return i18n.T(l, "injected.lost_tasks_n", i18n.Args{"count": n})
			}
			return i18n.T(l, "injected.lost_tasks")
		}
	}
	return in.Line
}
