package supervision

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/todorecord"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

type Escalation = todorecord.Escalation

// EscalationTextMost bounds the report text an escalation keeps, in characters.
const EscalationTextMost = 600

// Escalate is the escalation a supervisor's report of kind with text at makes; nil for a report that asks nothing
// (progress).
func Escalate(kind, text, from string, at time.Time) *Escalation {
	if kind != "question" && kind != "blocked" {
		return nil
	}
	return &Escalation{Kind: kind, Text: textfmt.Clip(textfmt.OneLine(text), EscalationTextMost),
		From: from, Body: textfmt.Clip(strings.TrimSpace(text), 4000), At: at.UTC()}
}

// PersonaLink: source is a page of Persona's own web app at web ("" when it has no public address).
func PersonaLink(source, web string) bool {
	source, web = strings.ToLower(strings.TrimSpace(source)), strings.ToLower(strings.TrimRight(web, "/"))
	return web != "" && (source == web || strings.HasPrefix(source, web+"/") || strings.HasPrefix(source, web+"?") ||
		strings.HasPrefix(source, web+"#"))
}

// WaitRefused is the refusal of a wait on to-do id that waits on Main or the owner: question names the to-do whose
// supervisor Agent's question is open; without one the wait's source is a page of Persona's own. asker says the caller is the supervisor Agent that would wait; anyone else is the one to act.
func WaitRefused(id, question string, asker bool) error {
	why, act := "its source is a Persona page", "act on that page yourself, or ask the owner"
	switch {
	case question != "" && asker:
		why = "waits on your open question to Main or the owner; see open_question in todo_get " + question
	case question != "":
		why, act = "waits on its supervisor Agent's open question; see open_question in todo_get "+question,
			"answer it with agent_send to the supervisor, or ask the owner and send them their choice"
	}
	if asker {
		return fmt.Errorf("wait is refused: task %s %s. A question to Main or the owner is not an outside wait: its answer "+
			"arrives as a message, so stop now and wait for it; for a choice only the owner can make, use your runtime's native "+
			"question tool. wait is only for a PR, CI, a third party or a date", id, why)
	}
	return fmt.Errorf("wait is refused: task %s %s. That is not an outside wait: %s. wait is only for a PR, CI, a third party or a date", id, why, act)
}

// FenceQuestion refuses e, an escalation for to-do id, when it is a question from the supervisor Agent whose closeout
// review (closeout, awaiting says Main has yet to decide on it) awaits Main: an open question blocks acceptance, so it
// would block the very closeout it submitted. Any other report passes (nil).
func FenceQuestion(id string, e *Escalation, awaiting bool, closeout *TaskReview) error {
	if e == nil || e.Kind != "question" || !awaiting || closeout == nil || closeout.Reviewer != e.From {
		return nil
	}
	return fmt.Errorf("question is refused: your review of task %s awaits Main's closeout, and an open question would block "+
		"that acceptance. Report what Main should know with report_to_supervisor kind progress; if Main sends the task back "+
		"for rework, review it and submit again. For a choice only the owner can make, use your runtime's native question tool", id)
}

// EscalationLevel keeps urgent or irreversible owner decisions at the highest push level.
func EscalationLevel(irreversible, urgent bool) string {
	if irreversible || urgent {
		return assistantwire.LevelP0
	}
	return assistantwire.LevelP1
}

// ParkedAboveNote is what a supervisor Agent is told when the conversation above it parked the task (task_review wait)
// and its report of a block is kept on the to-do instead of waking that conversation again ("" for other reports).
func ParkedAboveNote(blocked bool) string {
	if !blocked {
		return ""
	}
	return " The conversation above has this task parked and is not woken again for this block; it reads it on the to-do when its wait ends."
}

func ReadEscalation(raw json.RawMessage) *Escalation { return todorecord.ReadEscalation(raw) }
