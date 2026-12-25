package prompts

import "strings"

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
	Records           CompactRecovery // within its own budget (CompactRecovery.Within), so the brief cannot crowd it out
	Recent            []string
}

// RenderSessionRolloverHandoff renders assistant/session_rollover_handoff.
func RenderSessionRolloverHandoff(d SessionRolloverHandoff) string {
	return render("assistant/session_rollover_handoff", d)
}

// RenderSessionRolloverRequest asks the outgoing agent for its own continuity brief.
func RenderSessionRolloverRequest(id, language string) string {
	return render("assistant/session_rollover_request", struct{ ID, Language string }{id, language})
}
