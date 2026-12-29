package assistant

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// TodoSource is where a todo came from: the channel, chat and message of the request, and whether the report back was
// stopped or made.
type TodoSource = managerstore.TodoSource

// dropSourcePlan cancels the report planned for todo id, if it was not told yet.
func (s *Service) dropSourcePlan(id string) {
	todoRead := s.todos.Read()
	t, ok := todoRead.Find(id)
	planned := ok && t.Source != nil && t.Source.ReportDueAt != "" && t.Source.ReportedAt == ""
	todoRead.Close()
	if !planned {
		return
	}
	if st := s.todoDB(); st != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := st.ClearTodoSourcePlan(ctx, id); err != nil {
			s.logf("todo %s: drop the report back's plan: %v", id, err)
			return
		}
	}
	todoEdit := s.todos.Edit()
	if t, ok := todoEdit.Find(id); ok && t.Source != nil && t.Source.ReportedAt == "" {
		t.Source.ReportText, t.Source.ReportDueAt, t.Source.ReportFullReply = "", "", false
	}
	todoEdit.Close()
}
