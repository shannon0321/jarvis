package assistant

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The done receipt lists the brief's criteria as they stood when the agent stopped, read from the supervision
// ledger's per-criterion state (the one the agent reported is met with its evidence, the other still unchecked). Once the
// review accepted the work, the conclusion ask records the verdict and the task's page keeps each criterion with its
// result and what was done beyond the brief (#10380).
func TestReceiptListsTheBriefsCriteria(t *testing.T) {
	s, f, todo := conclusionService(t, false)
	ctx := context.Background()
	agentTurn(s, f, proto.StatusWorking, "", 0)
	if err := s.recordCriterionReports(ctx, todo, "box", "s1", []criterionReport{{Number: 1, State: "met", Evidence: "pull/12 merged"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	waitsForReview(t, s, f, todo.ID, "PR #12 已合并 https://code.example.com/a/b/pull/12")
	var receipt receiptBody
	waitFor(t, "the done receipt", func() bool {
		items, _, err := s.feed(ctx, "conv1", time.Time{})
		if err != nil {
			return false
		}
		for _, it := range items {
			if it.Kind == feedReceipt && it.Ref == todo.ID {
				_ = json.Unmarshal(it.Body, &receipt)
			}
		}
		return receipt.State == "done"
	})
	if len(receipt.Criteria) != 2 || receipt.Criteria[0].Criterion != "PR 合并到 master" || receipt.Criteria[0].State != criterionMet ||
		receipt.Criteria[0].Evidence != "pull/12 merged" || receipt.Criteria[1].State != criterionUnchecked || receipt.CriteriaMore != 0 {
		t.Fatalf("receipt = %+v", receipt)
	}
	reviewTask(t, s, todo.ID, map[string]any{"accept": map[string]any{
		"evidence":  []map[string]any{{"criterion": 1, "proof": "已合并"}, {"criterion": 2, "proof": "两种截图已核对"}},
		"also_done": []string{"补了回归测试"}}})
	waitFor(t, "the conclusion ask", func() bool {
		a := askOf(s, todo.ID)
		return a != nil && a.Outcome == outcomeDone
	})
	if brief, ok := s.briefOfTodo(todo.ID); !ok || brief.Result == nil || brief.Result.Todo != todo.ID || len(brief.Result.Criteria) != 2 ||
		brief.Result.Criteria[0].State != criterionMet || brief.Result.Criteria[1].State != criterionMet ||
		len(brief.Result.AlsoDone) != 1 {
		t.Fatalf("the task's result was not kept for its page: %+v", brief.Result)
	}
}
