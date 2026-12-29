package assistant

import (
	"context"
	"strings"
)

// Record the owner’s later reply on the expired card.
func (s *Service) recordLateAnswer(a askTodo, choices []askChoice) {
	st, ok := s.fleetStore().(lateAnswerer)
	if !ok || a.Interaction == "" || len(choices) == 0 {
		return
	}
	answers := map[string]string{}
	for _, c := range choices {
		q := askedQuestion(a, c.Question)
		if q == "" || strings.TrimSpace(c.Choice) == "" {
			continue
		}
		answers[q] = c.Choice
	}
	if len(answers) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), historyTimeout)
	defer cancel()
	if _, err := st.LateAnswer(ctx, a.Interaction, answers, "", ""); err != nil {
		s.logf("question %s: record the answer after expiry: %v", a.Interaction, err)
	}
}

// askedQuestion is the question of a that q names: as asked, or as a decision clipped it (decisionText); "" for none.
func askedQuestion(a askTodo, q string) string {
	q = strings.TrimSpace(q)
	for _, asked := range a.Questions {
		if asked == q || decisionText(asked) == q {
			return asked
		}
	}
	return ""
}
