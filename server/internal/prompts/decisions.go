package prompts

import (
	"strings"
	"unicode/utf8"
)

// The short messages assistant/decisions types into conversations. Their markers are recognised in injected.go.
const (
	DecisionDispatchMarker      = "<persona-decision />"
	DecisionResumedMarker       = "<persona-decision-resumed />"
	DecisionClarificationMarker = "<persona-decision-clarification />"
)

// DecisionWakeKind is the semantic kind of a Persona decision delivery.
type DecisionWakeKind string

const (
	DecisionDispatchWake DecisionWakeKind = "decision"
	DecisionResumeWake   DecisionWakeKind = "decision_resumed"
	DecisionClarifyWake  DecisionWakeKind = "decision_clarification"
)

// RenderDecisionWake keeps the model's prompt and the delivery receipt independent of transcript classification.
func RenderDecisionWake(kind DecisionWakeKind, body string) string {
	return personaSystemInput(string(kind), string(kind), body)
}

func isDecisionWake(kind string) bool {
	switch DecisionWakeKind(kind) {
	case DecisionDispatchWake, DecisionResumeWake, DecisionClarifyWake:
		return true
	}
	return false
}

func legacyDecisionMarker(kind string) string {
	switch DecisionWakeKind(kind) {
	case DecisionDispatchWake:
		return DecisionDispatchMarker
	case DecisionResumeWake:
		return DecisionResumedMarker
	case DecisionClarifyWake:
		return DecisionClarificationMarker
	}
	return ""
}

// DecisionPointer is one decision the owner resolved: its id and the action they picked (both checked ASCII ids).
// Custom is true when the owner entered a free-form custom decision instead of a preset button.
type DecisionPointer struct {
	ID, Action string
	Custom     bool
}

// DecisionDispatch is what the main conversation gets when the owner resolved decisions it should act on: one line
// per decision, under 150 bytes for one.
type DecisionDispatch struct {
	Items []DecisionPointer
}

func RenderDecisionDispatch(items []DecisionPointer) string {
	return render("decisions/owner_resolved", DecisionDispatch{Items: items})
}

// DecisionResumed is what a to-do's work gets when the decision it waited on closed, under 250 bytes: the
// decision, how it closed, and clipped the external reference and a line of evidence.
type DecisionResumed struct {
	ID, Outcome, Ref, Evidence string
}

const (
	resumedRefBytes      = 40
	resumedEvidenceBytes = 64
)

func RenderDecisionResumed(r DecisionResumed) string {
	r.Ref = clipLineBytes(r.Ref, resumedRefBytes)
	r.Evidence = clipLineBytes(r.Evidence, resumedEvidenceBytes)
	return render("decisions/todo_resumed", r)
}

// DecisionAnswered is what the work that asked gets when the owner answered a question Persona queued for them: the
// decision, the question and the answer (the option they picked or their custom decision, plus their note), each
// clipped to one line, the to-do the answer is kept on ("" for a question bound to none) and what its worker said last
// when it has stopped. It opens with DecisionResumedMarker.
type DecisionAnswered struct {
	ID, Question, Answer, Note, Todo, Last string
	Custom                                 bool
}

const (
	answeredQuestionBytes = 120
	answeredAnswerBytes   = 240
	answeredNoteBytes     = 420
	answeredLastBytes     = 240
)

func RenderDecisionAnswered(a DecisionAnswered) string {
	a.Question = clipLineBytes(a.Question, answeredQuestionBytes)
	a.Answer = clipLineBytes(a.Answer, answeredAnswerBytes)
	a.Note = clipLineBytes(a.Note, answeredNoteBytes)
	a.Last = clipLineBytes(a.Last, answeredLastBytes)
	return render("decisions/owner_answered", a)
}

// DecisionBatchItem is one resolved decision inside a batched <persona-decision-resumed /> wake.
// Answered questions carry Question and Answer (with Custom true for owner free-form decisions); closed external
// decisions carry Outcome, Ref and Evidence. Both carry Note and Todo when present. Last is as in DecisionAnswered.
type DecisionBatchItem struct {
	ID, Question, Answer, Outcome, Ref, Evidence, Note, Todo, Last string
	Custom                                                         bool
}

// DecisionResumedBatch aggregates multiple resolved decisions targeting the same conversation into one wake.
type DecisionResumedBatch struct {
	Items []DecisionBatchItem
}

func RenderDecisionResumedBatch(items []DecisionBatchItem) string {
	out := make([]DecisionBatchItem, len(items))
	for i, it := range items {
		it.Question = clipLineBytes(it.Question, answeredQuestionBytes)
		it.Answer = clipLineBytes(it.Answer, answeredAnswerBytes)
		it.Ref = clipLineBytes(it.Ref, resumedRefBytes)
		it.Evidence = clipLineBytes(it.Evidence, resumedEvidenceBytes)
		it.Note = clipLineBytes(it.Note, answeredNoteBytes)
		it.Last = clipLineBytes(it.Last, answeredLastBytes)
		out[i] = it
	}
	return render("decisions/owner_answered_batch", DecisionResumedBatch{Items: out})
}

// DecisionClarification is what the main conversation gets when the owner asks for clarification on a pending
// decision card without picking an option. The decision remains pending in Needs you; it opens with
// DecisionClarificationMarker and never resolves or resumes the decision.
type DecisionClarification struct {
	ID, Title, Options, Question, Todo string
}

const (
	clarifyTitleBytes    = 160
	clarifyOptionsBytes  = 240
	clarifyQuestionBytes = 400
)

func RenderDecisionClarification(c DecisionClarification) string {
	c.Title = clipLineBytes(c.Title, clarifyTitleBytes)
	c.Options = clipLineBytes(c.Options, clarifyOptionsBytes)
	c.Question = clipLineBytes(c.Question, clarifyQuestionBytes)
	return render("decisions/owner_clarify", c)
}

// DecisionQueued answers the main conversation's ask_escalate that put a supervisor's open question (no card carries
// it) in the owner's queue as decision ID for task Todo; Created is false when its card was already there.
type DecisionQueued struct {
	ID, Todo string
	Created  bool
}

func RenderDecisionQueued(q DecisionQueued) string {
	return render("decisions/question_queued", q)
}

// clipLineBytes is s on one line, its markers defused, at most n bytes, cut at a character boundary ("…" marks a
// cut).
func clipLineBytes(s string, n int) string {
	s = strings.Join(strings.Fields(escapePersonaTags(s)), " ")
	if len(s) <= n {
		return s
	}
	const more = "…"
	cut := n - len(more)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + more
}
