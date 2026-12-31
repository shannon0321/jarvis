package assistant

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/repository"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

// workerReportedDone supplies the ledger receipt for review fixtures whose
// worker is still finishing the turn. No criterion proof comes from it.
func workerReportedDone(t *testing.T, s *Service, id string) {
	t.Helper()
	task := todoNow(s, id)
	for link := range s.activeTaskLinks(task) {
		if link.Supervisor {
			continue
		}
		row, listed := s.session(t.Context(), link.Machine, link.Session)
		if listed && !supervision.LiveSession(row) {
			continue
		}
		s.keepDoneReport(t.Context(), task, link.Machine, link.Session, todorecord.DoneReport{
			Turn: s.workerTurnKey(task, row), At: time.Now().UTC(), Text: "Ready for review.",
		})
	}
}

func TestRunningWorkerMustReportBeforeManualAcceptance(t *testing.T) {
	s, f, task := newSupervisedServiceOn(t, todoTestDB(t))
	holdDigests(s)
	w := task.Agents[0]
	f.setSessions(w.MachineID, workerRow(w, proto.StatusWorking, time.Now()))
	memberReport(t, s, w.MachineID, w.SessionID, "progress", "All checks passed")
	if _, err := acceptReview(s, task.ID, nil); err == nil || !strings.Contains(err.Error(), "report_to_supervisor") {
		t.Fatalf("reviewer's proof with only a progress update: %v", err)
	}
	memberReport(t, s, w.MachineID, w.SessionID, "done", "The checks passed")
	if todoNow(s, task.ID).DoneAt != nil {
		t.Fatal("the report closed the task without Main")
	}
	if _, err := acceptReview(s, task.ID, nil); err != nil || todoNow(s, task.ID).DoneAt == nil {
		t.Fatalf("manual acceptance after completion report: %v", err)
	}
}

func TestWorkerAcceptanceRequiresObservedOrReportedCompletion(t *testing.T) {
	s, f, task := newSupervisedService(t)
	w := task.Agents[0]
	f.setSessions(w.MachineID)
	if _, err := acceptReview(s, task.ID, nil); err == nil {
		t.Fatal("missing inventory became completion proof")
	}
	row := workerRow(w, proto.StatusWorking, time.Now())
	row.Facets = &proto.SessionFacets{Turn: &proto.TurnState{ID: "first", Open: true}}
	f.setSessions(w.MachineID, row)
	memberReport(t, s, w.MachineID, w.SessionID, "done", "Finished")
	// A different worker starting later advances the shared task clock.
	s.tasks.mu.Lock()
	s.tasks.working[task.ID] = time.Now().Add(time.Second)
	s.tasks.mu.Unlock()
	if _, err := acceptReview(s, task.ID, nil); err != nil {
		t.Fatalf("another worker invalidated this worker's report: %v", err)
	}
}

func TestWorkerStartsDuringDeliveryCheck(t *testing.T) {
	st := newMemRepoStore()
	s, f, task := newSupervisedServiceOn(t, st)
	w := task.Agents[0]
	f.setSessions(w.MachineID, workerRow(w, proto.StatusIdle, time.Now()))
	bindRepos(st, task.ID, "o/r")
	if _, err := st.SetTodoRepositoryLinks(t.Context(), task.ID, "repo_o_r", repository.LinksInput{Links: []repository.LinkInput{{URL: "https://github.com/o/r/issues/9"}}}); err != nil {
		t.Fatal(err)
	}
	s.issueForge = testIssueState(func(context.Context, string, int) (string, error) {
		f.setSessions(w.MachineID, workerRow(w, proto.StatusWorking, time.Now()))
		return "closed", nil
	})
	if _, err := acceptReview(s, task.ID, nil); err == nil || !strings.Contains(err.Error(), "report_to_supervisor") || todoNow(s, task.ID).DoneAt != nil {
		t.Fatalf("accepted work that resumed during delivery verification: %v", err)
	}
}

func TestReviewRetiresOnlyAppliedOccurrences(t *testing.T) {
	fx := newAttachedSupervisorFixtureOn(t, todoTestDB(t))
	s, v := fx.s, fx.todo.Supervision
	freezeDigestTimers(t.Context(), s)
	old := superviseSignal{Todo: fx.todo.ID, Kind: sigWorkerStopped, Key: "first", Machine: "box", Session: fx.worker.SessionID}
	newer := old
	newer.Key = "second"
	check := superviseSignal{Todo: fx.todo.ID, Kind: sigCheckDue, Key: "check"}
	fault := superviseSignal{Todo: fx.todo.ID, Kind: sigWorkerFault, Key: "fault"}
	receipts := []supervision.DeliveryReceipt{
		supervision.Receipt(old.SignalValue(), v.Supervisor, v.Revision),
		supervision.Receipt(check.SignalValue(), v.Supervisor, v.Revision),
		supervision.Receipt(fault.SignalValue(), v.Supervisor, v.Revision+1),
	}
	key := s.sessionKey("box", fx.lead.SessionID)
	batch := map[string][]supervision.DeliveryReceipt{old.Todo: receipts}
	finish := s.supervise.runs.OfferDelivery(key, supervision.Targets{old.Todo: {sigWorkerStopped, sigCheckDue, sigWorkerFault}}, batch)
	s.supervise.runs.NativeApplied(key, supervision.DeliveryID(supervision.WithDelivery(t.Context(), batch)))
	finish(false)
	for _, g := range []superviseSignal{old, check, fault, newer} {
		s.signal(g)
	}
	fx.parkFor(t, "8m", "Wait for the external check")
	verify := func(where string, pending map[string]superviseSignal) {
		t.Helper()
		if _, exists := pending[check.id()]; exists || pending[newer.id()].Key != newer.Key || pending[fault.id()].Key != fault.Key {
			t.Errorf("%s pending after review: %+v", where, pending)
		}
	}
	s.supervise.mu.Lock()
	verify("memory", s.supervise.Pending)
	s.supervise.mu.Unlock()
	verify("durable", storedSupervisePending(t, s))
}
