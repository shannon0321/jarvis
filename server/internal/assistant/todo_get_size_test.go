package assistant

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// A to-do shaped like the reads measured in production (11 KB of notes, four criteria with long evidence and their
// records, seventeen decisions) is read in under 6 KB, and again after a manager restart in under 4 KB.
func TestTodoGetProductionShapedReadStaysSmall(t *testing.T) {
	store := todoTestDB(t)
	s, _, todo := newSupervisedServiceOn(t, store)
	ctx := t.Context()
	notes := strings.Repeat("Background and constraints for the release pipeline work, including rollback rules. ", 130)
	if _, err := s.editTodo(ctx, todo.ID, managerstore.TodoEdit{Notes: &notes}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	doneWhen := []string{"Unit tests pass with the race detector", "Privacy scan is clean", "Root package does not grow", "Archguard passes"}
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool {
		v.DoneWhen = doneWhen
		v.Criteria, v.CriterionEvidence = nil, nil
		for i, c := range doneWhen {
			proof := fmt.Sprintf("PROOF_%d ", i) + strings.Repeat("command output line ok ", 45)
			v.Criteria = append(v.Criteria, managerstore.TodoCriterion{Criterion: c, State: "met", Evidence: proof, At: &now, By: "supervisor:box/lead"})
			v.CriterionEvidence = append(v.CriterionEvidence, assistantwire.CriterionEvidence{CriterionID: c, SubjectFingerprint: fmt.Sprintf("commit:%040d", i),
				VerifierID: "box/lead", Policy: "cacheable", Result: "pass", VerifiedAt: now.Add(-time.Minute), TTL: 3600, Proof: proof})
		}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	for i := range 17 {
		row := managerstore.TodoDecisionRow{ID: fmt.Sprintf("d%02d", i), TodoID: todo.ID, Question: fmt.Sprintf("How should step %d handle the rollback window?", i),
			Choice: "Keep the previous artifact for one release and verify it before switching traffic over.", Reason: "the owner asked for a safe rollback",
			Source: managerstore.DecisionManual, SourceMessage: fmt.Sprintf("m%02d", i), CreatedAt: now.Add(time.Duration(i) * time.Minute)}
		if ok, err := store.InsertTodoDecision(ctx, row); err != nil || !ok {
			t.Fatalf("decision %d: %v %v", i, ok, err)
		}
	}
	read := func(s *Service) string {
		t.Helper()
		text, err := s.toolTodoGet(ctx, "server", "conv2", mustJSON(map[string]any{"id": todo.ID}))
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	first := read(s)
	restarted, _ := newQuietServiceOn(t, store)
	again := read(restarted)
	t.Logf("production-shaped todo_get: first=%d bytes, after a restart=%d bytes", len(first), len(again))
	if len(first) > 6000 || len(again) > 4000 { // the same to-do on the trunk before: 19888 bytes on every read
		t.Fatalf("todo_get is too large: first=%d again=%d\n%s", len(first), len(again), again)
	}
}
