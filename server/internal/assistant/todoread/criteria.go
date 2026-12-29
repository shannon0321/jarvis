package todoread

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

// CriterionConversations reads each check's recorder from its own ledger entry.
func CriterionConversations(rows []managerstore.TodoCriterion, conversation func(string) *assistantwire.TodoConversationRef) map[string]assistantwire.TodoConversationRef {
	var out map[string]assistantwire.TodoConversationRef
	for _, row := range rows {
		id, recorded := strings.CutPrefix(row.By, todorecord.CriterionBySupervisor)
		if !recorded {
			continue
		}
		if by := conversation(id); by != nil {
			if out == nil {
				out = make(map[string]assistantwire.TodoConversationRef)
			}
			out[row.Criterion] = *by
		}
	}
	return out
}
