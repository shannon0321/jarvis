package assistant

import "github.com/shannon0321/jarvis/server/internal/assistant/todo"

const sourceReview = "review"

func (s *Service) reviewerSessions() map[[2]string]bool {
	todoRead := s.todos.Read()
	defer todoRead.Close()
	return reviewerSessionsIn(todoRead)
}

// reviewerSessionsLocked is reviewerSessions with a pinned inventory.
func reviewerSessionsIn(todoRead todo.Inventory) map[[2]string]bool {
	var out map[[2]string]bool
	for _, t := range todoRead.Entries() {
		for _, a := range t.Agents {
			if a.Source == sourceReview {
				if out == nil {
					out = map[[2]string]bool{}
				}
				out[[2]string{a.MachineID, a.SessionID}] = true
			}
		}
	}
	return out
}

func (s *Service) isReviewer(machine, sid string) bool {
	return s.reviewerSessions()[[2]string{machine, sid}]
}
