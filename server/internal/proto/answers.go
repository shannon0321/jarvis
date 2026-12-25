package proto

import (
	"reflect"
	"sort"
	"strings"
)

// QuestionAnswer is one question of a card and what the user answered.
type QuestionAnswer struct {
	Question, Answer string
}

// HasDuplicateQuestionText reports whether two questions have the same text after trimming surrounding whitespace.
// Answers are keyed by the question text (Resolution.Answers), so alike-worded questions could not each carry one.
func HasDuplicateQuestionText(qs []Question) bool {
	seen := make(map[string]bool, len(qs))
	for _, q := range qs {
		t := strings.TrimSpace(q.Question)
		if seen[t] {
			return true
		}
		seen[t] = true
	}
	return false
}

// QuestionAnswers pairs a question card's questions with the answers, in the card's order; answers keyed by a
// question the card does not have (an older app's) follow, sorted. Shared by the assistant's record of an answered
// card and the hub's todo decisions (#1618).
func QuestionAnswers(ix Interaction, r Resolution) []QuestionAnswer {
	var out []QuestionAnswer
	seen := map[string]bool{}
	for _, q := range ix.Questions {
		if a, ok := r.Answers[q.Question]; ok {
			out = append(out, QuestionAnswer{Question: q.Question, Answer: a})
			seen[q.Question] = true
		}
	}
	var rest []string
	for q := range r.Answers {
		if !seen[q] {
			rest = append(rest, q)
		}
	}
	sort.Strings(rest)
	for _, q := range rest {
		out = append(out, QuestionAnswer{Question: q, Answer: r.Answers[q]})
	}
	return out
}

// UserAllowed and UserDenied read the resolution of a permission card only the user may answer (a persona_settings
// change): the user's own allow or deny. Neither holds for a card that expired, was dismissed, withdrawn or cancelled,
// or that someone else answered for the user (AnsweredBy: the assistant, a supervising conversation). The tool waiting
// on it then says nobody answered, never that the user declined (#3722).
func (r Resolution) UserAllowed() bool { return r.answeredByUser() && *r.Allow }

// UserDenied: see UserAllowed.
func (r Resolution) UserDenied() bool { return r.answeredByUser() && !*r.Allow }

// Allowed reads the resolution of an agent's own permission request: allowed by the user, or for them by the main
// conversation (AnsweredByAssistant).
func (r Resolution) Allowed() bool {
	return r.Allow != nil && *r.Allow && (r.AnsweredBy == "" || r.AnsweredBy == AnsweredByAssistant) && !r.Dismiss && !r.Cancel
}

func (r Resolution) answeredByUser() bool {
	return r.Allow != nil && r.AnsweredBy == "" && !r.Dismiss && !r.Cancel
}

// IsQuestionCancel rejects mixed resolutions so cancellation can never carry an
// answer, approval, terminal input, or another action along with it.
func (r Resolution) IsQuestionCancel() bool {
	if !r.Cancel {
		return false
	}
	r.Cancel = false
	return reflect.ValueOf(r).IsZero()
}
