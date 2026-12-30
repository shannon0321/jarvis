package prompts

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// SessionRolloverBrief is what the main conversation writes for its next native segment: session_rollover's arguments.
type SessionRolloverBrief struct {
	UserDecisionsVerbatim []string `json:"user_decisions_verbatim,omitempty"`
	ActiveTasksSummary    string   `json:"active_tasks_summary,omitempty"`
	NonNegotiableRules    []string `json:"non_negotiable_rules,omitempty"`
	WaitingForUser        []string `json:"waiting_for_user,omitempty"`
	Notes                 string   `json:"notes,omitempty"`
}

func (b SessionRolloverBrief) fields() []string {
	out := append([]string{b.ActiveTasksSummary, b.Notes}, b.UserDecisionsVerbatim...)
	return append(append(out, b.NonNegotiableRules...), b.WaitingForUser...)
}

// Empty: nothing in b but white space.
func (b SessionRolloverBrief) Empty() bool {
	return strings.TrimSpace(strings.Join(b.fields(), "")) == ""
}

// Size is how many bytes b's fields hold.
func (b SessionRolloverBrief) Size() int { return len(strings.Join(b.fields(), "")) }

// Within is b in at most n bytes of text. The fields take their room in the order of what a next segment can least do
// without: what waits on the owner, the open tasks, the rules, the owner's decisions, the notes. A field or list entry
// is clipped to the room left when it comes to it, and left out when there is none.
func (b SessionRolloverBrief) Within(n int) SessionRolloverBrief {
	take := func(s string) string {
		s = textfmt.ClipBytes(s, n)
		n -= len(s)
		return s
	}
	list := func(in []string) (out []string) {
		for _, s := range in {
			if s = take(s); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	var out SessionRolloverBrief
	out.WaitingForUser = list(b.WaitingForUser)
	out.ActiveTasksSummary = take(b.ActiveTasksSummary)
	out.NonNegotiableRules = list(b.NonNegotiableRules)
	out.UserDecisionsVerbatim = list(b.UserDecisionsVerbatim)
	out.Notes = take(b.Notes)
	return out
}

// SessionRolloverHandoff is what the main conversation's next native segment starts with: the brief of the one before
// it, the same records a compaction restores, and the last words of both sides.
type SessionRolloverHandoff struct {
	RolloverID        string
	PreviousSessionID string
	TranscriptRef     string
	RolloverAt        string
	Reason            string
	Brief             SessionRolloverBrief
	WatermarkSeq      int
	Records           []RecoverySection // within its own budget (CompactRecovery.Within), so the brief cannot crowd it out
	Recent            []string
}

// RenderSessionRolloverHandoff renders assistant/session_rollover_handoff.
func RenderSessionRolloverHandoff(d SessionRolloverHandoff) string {
	return render("assistant/session_rollover_handoff", d)
}

// RenderSessionRolloverResume sets the next segment going when to-dos wait on it and nothing else is on its way.
func RenderSessionRolloverResume() string { return render("assistant/session_rollover_resume", nil) }

// RenderSessionRolloverRequest asks the outgoing agent for its own continuity brief.
func RenderSessionRolloverRequest(id, language string) string {
	return render("assistant/session_rollover_request", struct{ ID, Language string }{id, language})
}
