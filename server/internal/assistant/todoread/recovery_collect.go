package todoread

import (
	"context"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// DecisionStore reads the decisions recorded on a to-do. One that also reads every to-do's since a time
// (TodoDecisionsSince) is read once for the main conversation instead of once per to-do.
type DecisionStore interface {
	ListTodoDecisions(ctx context.Context, todoID string, all bool) ([]managerstore.TodoDecisionRow, error)
}

type recentDecisions interface {
	TodoDecisionsSince(context.Context, time.Time) ([]managerstore.TodoDecisionRow, error)
}

// RecoveryDecisions are the recorded decisions a conversation that lost its context is given of the to-dos ids, in
// scope with when each closed (nil: open), and how many were left out (RecoveryDecisionEntries): a worker's all, the
// main conversation's of the last seven days. A read that fails is logged and left out.
func RecoveryDecisions(ctx context.Context, st DecisionStore, ids []string, scope map[string]*time.Time, worker bool, now time.Time,
	logf func(string, ...any), turnButton func(string) bool) ([]prompts.RecoveryEntry, int) {
	var decisions []managerstore.TodoDecisionRow
	recent, bulk := st.(recentDecisions)
	week := now.AddDate(0, 0, -7)
	for _, id := range ids {
		if st == nil || !worker && bulk {
			break
		}
		rows, err := st.ListTodoDecisions(ctx, id, false)
		if err != nil {
			logf("compact recovery: decisions unavailable for %s", id)
			continue
		}
		for _, r := range rows {
			if worker || !r.CreatedAt.Before(week) {
				decisions = append(decisions, r)
			}
		}
	}
	if bulk && !worker {
		rows, err := recent.TodoDecisionsSince(ctx, week)
		if err != nil {
			logf("compact recovery: recent decisions unavailable")
		}
		for _, r := range rows {
			if _, ok := scope[r.TodoID]; ok && err == nil {
				decisions = append(decisions, r)
			}
		}
	}
	return RecoveryDecisionEntries(decisions, scope, now, turnButton)
}

// RecoveryOrder orders a compacted conversation's to-dos: those whose supervision waits on a review, the owner or an
// escalation (pending) first, then the most recently changed, then by id.
func RecoveryOrder(pendingA, pendingB bool, updatedA, updatedB time.Time, idA, idB string) int {
	if pendingA != pendingB {
		if pendingA {
			return -1
		}
		return 1
	}
	if c := updatedB.Compare(updatedA); c != 0 {
		return c
	}
	return strings.Compare(idA, idB)
}
