package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/decisions"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

func storedReworkLedger(t *testing.T, s *Service, id string) *Supervision {
	t.Helper()
	rows, err := s.supervisionDB().ListTodoSupervision(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.TodoID == id {
			return supervisionFromRow(row)
		}
	}
	t.Fatalf("no review ledger for %s", id)
	return nil
}

func TestTaskReviewKeepsTenReworksAndNamesOnlyConsecutiveCriteria(t *testing.T) {
	s, f, task := newSupervisedServiceOn(t, todoTestDB(t))
	holdDigests(s)
	f.setSessions("box", workerRow(task.Agents[0], proto.StatusIdle, time.Now()))
	for i, criterion := range []int{1, 1, 2, 1, 1, 1, 1, 2, 2, 2} {
		round := i + 1
		gap := fmt.Sprintf("Missing evidence for attempt %d", round)
		args := reworkOneGap(task.ID, gap)
		args["rework"].(map[string]any)["criteria"] = []int{criterion}
		reply, err := reviewErr(s, task.ID, args)
		if err != nil || !strings.Contains(reply, fmt.Sprintf("Rework round %d ", round)) {
			t.Fatalf("round %d: %q, %v", round, reply, err)
		}
		wantHint := round == 6 || round == 7 || round == 10
		if strings.Contains(reply, "Change the approach") != wantHint ||
			wantHint && (!strings.Contains(reply, task.Supervision.DoneWhen[criterion-1]) ||
				!strings.Contains(reply, "a smaller piece, another Agent, or another model")) {
			t.Fatalf("round %d: hint wanted %v, got %q", round, wantHint, reply)
		}
		v := storedReworkLedger(t, s, task.ID)
		r := v.LastReview()
		if v.Round != round || len(v.Reviews) != round || r.Round != round || r.Note != gap ||
			len(r.Checks) != 1 || r.Checks[0].Criterion != task.Supervision.DoneWhen[criterion-1] || r.Checks[0].Met {
			t.Fatalf("round %d: %+v, last review %+v", round, v, r)
		}
	}
	if onlyTodo(s).ID != task.ID || len(f.sentToAgents()) != 10 {
		t.Fatal("the ten rounds should reach the original worker on the original task")
	}
}

func TestTaskReviewRetriesOneDurableReworkWithoutSpendingAnotherRound(t *testing.T) {
	db := todoTestDB(t)
	s, f, task := newSupervisedServiceOn(t, db)
	holdDigests(s)
	f.setSessions("box", workerRow(task.Agents[0], proto.StatusIdle, time.Now()))
	failSends(f, errors.New("synthetic delivery failure"))
	gap := "Test evidence is missing. " + strings.Repeat("x", 2510) + " quokka" // 2,543 characters
	args := reworkOneGap(task.ID, gap)
	reply, err := reviewErr(s, task.ID, args)
	if err == nil || !strings.Contains(err.Error(), "synthetic delivery failure") || strings.Contains(err.Error(), "agent_send") {
		t.Errorf("delivery failure: %q, %v", reply, err)
	}
	v := storedReworkLedger(t, s, task.ID)
	if v.Round != 0 || len(v.Reviews) != 1 || v.LastReview().Note != gap || v.LastReview().Round != 1 {
		t.Errorf("failed send spent round %d or lost intent: %+v", v.Round, v.LastReview())
	}
	failSends(f, nil)
	if reply, err = reviewErr(s, task.ID, args); err != nil || !strings.Contains(reply, "Rework round 1 ") {
		t.Errorf("retry: %q, %v", reply, err)
	}
	confirmed := storedReworkLedger(t, s, task.ID)
	if confirmed.Round != 1 || len(confirmed.Reviews) != 1 || !confirmed.LastReview().At.Equal(v.LastReview().At) {
		t.Errorf("retry changed verdict: round %d, %d reviews", confirmed.Round, len(confirmed.Reviews))
	}
	if sent := f.sentToAgents(); len(sent) == 0 || !strings.Contains(sent[len(sent)-1], gap) {
		t.Errorf("the worker did not get the whole note: %q", sent)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var ids []string
	for _, c := range f.calls {
		if c.Method == DeviceSessionSend {
			var p struct {
				ID string `json:"client_msg_id"`
			}
			if err := json.Unmarshal(c.Params, &p); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, p.ID)
		}
	}
	if len(ids) != 2 || ids[0] == "" || ids[0] != ids[1] {
		t.Errorf("delivery identities: %q", ids)
	}
}

func TestReworkReconcilesLostReplyAfterRestart(t *testing.T) {
	db := todoTestDB(t)
	s, f, task := newSupervisedServiceOn(t, db)
	holdDigests(s)
	f.setSessions("box", workerRow(task.Agents[0], proto.StatusIdle, time.Now()))
	failSends(f, nodeUnconfirmed)
	if _, err := reviewErr(s, task.ID, reworkOneGap(task.ID, "Add the assertion")); err == nil {
		t.Fatal("lost reply was treated as delivered")
	}
	v := storedReworkLedger(t, s, task.ID)
	if v.Round != 0 || v.LastReview().Handoff == nil || v.LastReview().Handoff.ID == "" {
		t.Fatalf("missing pending intent: round %d, %+v", v.Round, v.LastReview())
	}
	h := v.LastReview().Handoff
	f.answerNode(proto.MethodSessionEchoStatus, func(machine string, raw json.RawMessage) (any, error) {
		var p proto.SessionEchoParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if machine != "box" || p.SessionID != task.Agents[0].SessionID || p.ClientMsgID != h.ID {
			return nil, fmt.Errorf("wrong receipt probe: %+v", p)
		}
		return proto.SessionEchoStatus{State: proto.EchoSeen}, nil
	})
	restarted := newServiceOn(t, f, db)
	if err := restarted.ensureTodosLoaded(t.Context()); err != nil {
		t.Fatal(err)
	}
	got := storedReworkLedger(t, restarted, task.ID)
	if got.Round != 1 || len(got.Reviews) != 1 || sessionSends(f) != 1 {
		t.Fatalf("confirmed receipt: round %d, %d reviews, %d sends", got.Round, len(got.Reviews), sessionSends(f))
	}
}

func TestTaskLeaderReworkQuestionGrantsTenMoreOnTheSameTask(t *testing.T) {
	s, f, root, task := escalatingLeader(t)
	ctx := t.Context()
	rework := func(gap string) string {
		t.Helper()
		res := leaderCall(s, "task_review", reworkOneGap(task.ID, gap))
		if res.IsError {
			t.Fatalf("rework: %s", resultText(res))
		}
		return resultText(res)
	}
	for range 10 {
		rework("The previous check is missing")
	}
	if reply := rework("The latest check failed"); !strings.Contains(reply, "queued for the conversation above") {
		t.Fatalf("round 11: %s", reply)
	}
	waiting := storedReworkLedger(t, s, task.ID)
	e := waiting.Escalation
	if waiting.Round != 10 || len(waiting.Reviews) != 10 || e == nil || e.ReworkRound != 10 ||
		e.ReplyTo != root.Origin || !strings.Contains(e.Body, "The latest check failed") || !strings.Contains(e.Body, "I recommend continuing") {
		t.Fatalf("waiting ledger: %+v, question %+v", waiting, e)
	}
	rework("The latest check failed")
	s.sendDigest(ctx)
	messages := strings.Join(f.noticesTo(root.Origin), "\n")
	if strings.Count(messages, "The latest check failed") != 1 || !strings.Contains(messages, task.ID) || len(f.pushed()) != 0 ||
		!strings.Contains(messages, "rework.approve_question") || strings.Contains(messages, "or agent_send (reports)") {
		t.Fatalf("upward question: %q, pushes %v", messages, f.pushed())
	}
	if len(f.sentToAgents()) != 10 {
		t.Fatal("the question dispatched a round past the budget")
	}

	if _, err := runJSON(t, s, root.Origin, "agent_send", map[string]any{
		"session_id": "s1", "text": "Do not grant any more rounds to " + task.ID,
	}); err != nil {
		t.Fatal(err)
	}
	if v := storedReworkLedger(t, s, task.ID); v.Escalation == nil || v.Control.ReworkLimit != 0 {
		t.Fatalf("a chat refusal released the budget: %+v", v)
	}
	approve := reworkOneGap(task.ID, "Start with the smaller check.")
	approve["rework"].(map[string]any)["approve_question"] = todorecord.QuestionKey(task.ID, e.At)
	if reply, err := runJSON(t, s, root.Origin, "task_review", approve); err != nil || !strings.Contains(reply, "Rework round 11 ") {
		t.Fatalf("the upper approval did not send round 11: %q, %v", reply, err)
	}
	if v := storedReworkLedger(t, s, task.ID); v.Escalation != nil || v.Round != 11 || v.Control.ReworkLimit != 20 {
		t.Fatalf("the approval did not extend this task: %+v", v)
	}
	for round := 12; round <= 20; round++ {
		if reply := rework("The smaller check still fails"); !strings.Contains(reply, fmt.Sprintf("Rework round %d ", round)) {
			t.Fatalf("round %d: %s", round, reply)
		}
	}
	if reply := rework("One check remains"); !strings.Contains(reply, "at round 20") {
		t.Fatalf("round 21: %s", reply)
	}
	if _, err := runJSON(t, s, root.Origin, "task_review", approve); err == nil {
		t.Fatal("a previous approval granted another batch")
	}
	if v := storedReworkLedger(t, s, task.ID); v.Round != 20 || len(v.Reviews) != 20 || v.Escalation == nil ||
		v.Control.ReworkLimit != 20 || v.Escalation.ReworkRound != 20 || !v.Escalation.At.After(e.At) {
		t.Fatalf("the next group did not end at twenty: %+v", v)
	}
	if got := s.openTodos(ctx, func(*Todo) bool { return true }); len(got) != 2 {
		t.Fatalf("expected only the supervisor's task and its original worker task, got %d tasks", len(got))
	}
}

func TestMainReworkUsesOneOwnerDecisionAndOnlyItsAnswerExtendsTheBudget(t *testing.T) {
	s, f, task := newSupervisedServiceOn(t, todoTestDB(t))
	holdDigests(s)
	f.setSessions("box", workerRow(task.Agents[0], proto.StatusIdle, time.Now()))
	ctx := t.Context()
	for range 10 {
		reviewTask(t, s, task.ID, reworkVerb("The integration check still fails"))
	}
	for range 2 {
		reply := reviewTask(t, s, task.ID, reworkVerb("The integration check still fails"))
		if !strings.Contains(reply, "Needs you") {
			t.Fatalf("owner question: %q", reply)
		}
	}
	list, err := s.decisions.List(ctx)
	if err != nil || len(list) != 1 || list[0].TodoID != task.ID ||
		!strings.Contains(list[0].Card.Summary, "The integration check still fails") || len(list[0].Card.Actions) != 2 || list[0].Card.Recommend != "o1" {
		t.Fatalf("owner's queue: %+v, %v", list, err)
	}
	prior := list[0]
	approve := func(card decisions.Decision) {
		t.Helper()
		if _, err := s.decisions.Resolve(ctx, decisions.ResolveRequest{
			ID: card.ID, ActionID: card.Card.Recommend, ExpectedStateHash: card.StateHash,
		}); err != nil {
			t.Fatal(err)
		}
		s.decisions.Deliver(ctx)
	}

	other, err := s.decisions.Request(ctx, decisions.RequestArgs{
		Question: "Which example should we use?", Options: []string{"Use the small example"},
		Recommend: "1", TodoID: task.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	approve(other.Decision)
	if v := storedReworkLedger(t, s, task.ID); v.Control.ReworkLimit != 0 || v.Escalation == nil || v.Round != 10 {
		t.Fatalf("an unrelated decision released the budget: %+v", v)
	}
	approve(prior)
	if v := storedReworkLedger(t, s, task.ID); v.Control.ReworkLimit != 20 || v.Escalation != nil || v.Round != 10 {
		t.Fatalf("the answer did not extend the task: %+v", v)
	}
	if reply := reviewTask(t, s, task.ID, reworkVerb("Try the smaller case first")); !strings.Contains(reply, "Rework round 11 ") {
		t.Fatalf("next rework: %q", reply)
	}
}

func TestReworkQuestionRecoversOnceAcrossManagerRestarts(t *testing.T) {
	db := todoTestDB(t)
	s, _, root, task := escalatingLeaderOn(t, db)
	ctx := t.Context()
	if _, _, err := s.updateSupervision(ctx, task.ID, func(v *Supervision) bool { v.Round = 10; return true }); err != nil {
		t.Fatal(err)
	}
	const gap = "Recheck the example deployment"
	// Hold s's digest across the review and stop s before releasing it, modelling a
	// Manager that stops right after committing the ledger and before delivering the question.
	s.supervise.digestMu.Lock()
	result := leaderCall(s, "task_review", reworkOneGap(task.ID, gap))
	stopService := func(svc *Service) {
		stopped, stop := context.WithCancel(context.Background())
		stop()
		svc.running.Store(&stopped)
	}
	stopService(s)
	s.supervise.digestMu.Unlock()
	if result.IsError {
		t.Fatal(resultText(result))
	}
	// Recover a question whose ledger committed immediately before a Manager stop.
	e := storedReworkLedger(t, s, task.ID).Escalation
	if e == nil {
		t.Fatal("no durable question")
	}
	key := todorecord.QuestionKey(task.ID, e.At)
	if err := s.saveSupervisePending(func(pending map[string]superviseSignal) {
		for id, g := range pending {
			if g.Key == key {
				delete(pending, id)
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	restart := func() string {
		t.Helper()
		fresh, fake := newQuietServiceOn(t, db)
		holdDigests(fresh)
		lead, _ := todoSupervisorAgent(root)
		worker, _ := workerAgent(task)
		fake.setSessions("box", workerRow(lead, proto.StatusIdle, time.Now()), workerRow(worker, proto.StatusIdle, time.Now()))
		fresh.sendDigest(ctx)
		stopService(fresh)
		fresh.supervise.digestMu.Lock()
		fresh.supervise.digestMu.Unlock()
		return strings.Join(fake.noticesTo(root.Origin), "\n")
	}
	if first := restart(); strings.Count(first, gap) != 1 {
		t.Fatalf("the replacement Manager did not deliver the recorded question once: %q", first)
	}

	var fingerprints map[string]supervision.Fingerprint
	if _, err := db.Setting(ctx, superviseDedupKey, &fingerprints); err != nil {
		t.Fatal(err)
	}
	confirmed := false
	for id, receipt := range fingerprints {
		if receipt.Hash == key && receipt.Key == "" {
			confirmed = true
			receipt.At = e.At.Add(-time.Hour)
			fingerprints[id] = receipt
		}
	}
	if !confirmed {
		t.Fatal("the replacement Manager did not confirm delivery")
	}
	if err := db.PutSetting(ctx, superviseDedupKey, fingerprints); err != nil {
		t.Fatal(err)
	}
	if again := restart(); strings.Contains(again, gap) {
		t.Fatalf("a second restart repeated the already delivered question: %q", again)
	}
}

func TestMainCanAcceptWhenTheSupervisorAsksForMoreRework(t *testing.T) {
	s, _, root, task := escalatingLeader(t)
	if _, _, err := s.updateSupervision(t.Context(), task.ID, func(v *Supervision) bool { v.Round = 10; return true }); err != nil {
		t.Fatal(err)
	}
	if result := leaderCall(s, "task_review", reworkOneGap(task.ID, "Check the missing result")); result.IsError {
		t.Fatal(resultText(result))
	}
	workerReportedDone(t, s, task.ID)
	proof := acceptEveryCriterion(task)
	if result := leaderCall(s, "task_review", proof); !result.IsError {
		t.Fatalf("the asker bypassed the pending question: %s", resultText(result))
	}
	if reply, err := runJSON(t, s, root.Origin, "task_review", proof); err != nil || !strings.Contains(reply, "accepted and closed") {
		t.Fatalf("Main could not accept the work: %q, %v", reply, err)
	}
	if v := storedReworkLedger(t, s, task.ID); v.Round != 10 || v.Control.ReworkLimit != 0 || v.Escalation != nil || v.State != reviewAccepted {
		t.Fatalf("accepting the task did not consume the question without extending rework: %+v", v)
	}
}

func TestOwnerDeclineOrCustomAnswerDoesNotGrantMoreRework(t *testing.T) {
	for _, pick := range []string{"o2", decisions.ActionCustom} {
		t.Run(pick, func(t *testing.T) {
			s, f, task := newSupervisedServiceOn(t, todoTestDB(t))
			holdDigests(s)
			f.setSessions("box", workerRow(task.Agents[0], proto.StatusIdle, time.Now()))
			ctx := t.Context()
			if _, _, err := s.updateSupervision(ctx, task.ID, func(v *Supervision) bool { v.Round = 10; return true }); err != nil {
				t.Fatal(err)
			}
			reviewTask(t, s, task.ID, reworkVerb("Recheck the integration"))
			list, err := s.decisions.List(ctx)
			if err != nil || len(list) != 1 || len(list[0].Card.Actions) != 2 {
				t.Fatalf("owner's rework decision: %+v, %v", list, err)
			}
			if reply, err := reviewErr(s, task.ID, acceptEveryCriterion(task)); err == nil ||
				!strings.Contains(err.Error(), "Wait for the decision") || strings.Contains(err.Error(), "agent_send") {
				t.Fatalf("Main did not get the owner wait instruction: %q, %v", reply, err)
			}
			in := decisions.ResolveRequest{ID: list[0].ID, ActionID: pick, ExpectedStateHash: list[0].StateHash}
			if pick == decisions.ActionCustom {
				in.CustomText = "Stop reworking this task."
			}
			if _, err := s.decisions.Resolve(ctx, in); err != nil {
				t.Fatal(err)
			}
			s.decisions.Deliver(ctx)
			if v := storedReworkLedger(t, s, task.ID); v.Round != 10 || v.Control.ReworkLimit != 0 || v.Escalation != nil {
				t.Fatalf("a non-approval did not settle the question with its original limit: %+v", v)
			}
			if reply := reviewTask(t, s, task.ID, acceptEveryCriterion(task)); !strings.Contains(reply, "accepted and closed") {
				t.Fatalf("Main could not accept after the owner answered: %q", reply)
			}
		})
	}
}

func TestForwardedReworkQuestionNeedsTheOwnersApproval(t *testing.T) {
	s, _, root, task := escalatingLeader(t)
	ctx := t.Context()
	if _, _, err := s.updateSupervision(ctx, task.ID, func(v *Supervision) bool { v.Round = 10; return true }); err != nil {
		t.Fatal(err)
	}
	if result := leaderCall(s, "task_review", reworkOneGap(task.ID, "Verify the integration report")); result.IsError {
		t.Fatal(resultText(result))
	}
	before := storedReworkLedger(t, s, task.ID).Escalation
	if reply, err := runJSON(t, s, root.Origin, "ask_escalate", map[string]any{
		"todo_id": task.ID, "reason": "The owner chooses whether to keep reworking", "recommend": "Approve",
	}); err != nil || !strings.Contains(reply, "Needs you") {
		t.Fatalf("forward to the owner: %q, %v", reply, err)
	}
	late := reworkOneGap(task.ID, "Send another check")
	late["rework"].(map[string]any)["approve_question"] = todorecord.QuestionKey(task.ID, before.At)
	if _, err := runJSON(t, s, root.Origin, "task_review", late); err == nil {
		t.Fatal("Main approved after forwarding the decision to the owner")
	}
	if _, err := runJSON(t, s, root.Origin, "task_review", acceptEveryCriterion(task)); err == nil {
		t.Fatal("Main accepted after forwarding the decision to the owner")
	}
	cards, err := s.decisions.List(ctx)
	if err != nil || len(cards) != 1 || len(cards[0].Card.Actions) != 2 {
		t.Fatalf("owner's rework decision: %+v, %v", cards, err)
	}
	card := cards[0]
	if _, err := s.decisions.Resolve(ctx, decisions.ResolveRequest{
		ID: card.ID, ActionID: card.Card.Recommend, ExpectedStateHash: card.StateHash,
	}); err != nil {
		t.Fatal(err)
	}
	s.decisions.Deliver(ctx)
	if v := storedReworkLedger(t, s, task.ID); v.Round != 10 || v.Control.ReworkLimit != 20 || v.Escalation != nil {
		t.Fatalf("the owner did not extend the existing task: %+v", v)
	}
}

func TestReworkDoesNotDisplaceAnOrdinaryQuestionWaitingOnTheOwner(t *testing.T) {
	s, _, root, task := escalatingLeader(t)
	ctx := t.Context()
	if _, _, err := s.updateSupervision(ctx, task.ID, func(v *Supervision) bool { v.Round = 10; return true }); err != nil {
		t.Fatal(err)
	}
	report := leaderCall(s, "report_to_supervisor", map[string]any{
		"kind": "question", "todo_id": task.ID, "text": "Which release window should we use?",
	})
	if report.IsError {
		t.Fatal(resultText(report))
	}
	if res := s.mcpCall(ctx, "server", root.Origin, "decision_request", mustJSON(map[string]any{
		"todo_id": task.ID, "question": "Choose a release window", "recommend": "Friday", "options": []string{"Friday", "Monday"},
	}), true); res.IsError {
		t.Fatal(resultText(res))
	}
	cards, err := s.decisions.List(ctx)
	if err != nil || len(cards) != 1 || cards[0].Card.Title != "Choose a release window" {
		t.Fatalf("the ordinary decision did not reach the owner: %+v, %v", cards, err)
	}
	card := cards[0]
	if result := leaderCall(s, "task_review", reworkOneGap(task.ID, "Recheck the deployment")); result.IsError {
		t.Fatal(resultText(result))
	}
	budget := storedReworkLedger(t, s, task.ID).Escalation
	if budget == nil || budget.ReworkRound != 10 {
		t.Fatalf("the rework threshold did not open its own question: %+v", budget)
	}
	checkOwnerWait := func() {
		t.Helper()
		if reply, err := runJSON(t, s, root.Origin, "task_review", acceptEveryCriterion(task)); err == nil ||
			!strings.Contains(err.Error(), "waiting for the owner's answer") {
			t.Fatalf("acceptance missed the owner's pending ordinary decision: %q, %v", reply, err)
		}
	}
	checkOwnerWait()
	approve := reworkOneGap(task.ID, "Use the narrower check")
	approve["rework"].(map[string]any)["approve_question"] = todorecord.QuestionKey(task.ID, budget.At)
	if reply, err := runJSON(t, s, root.Origin, "task_review", approve); err != nil || !strings.Contains(reply, "Rework round 11 ") {
		t.Fatalf("the budget approval should still send its rework: %q, %v", reply, err)
	}
	checkOwnerWait()
	if _, err := s.decisions.Resolve(ctx, decisions.ResolveRequest{
		ID: card.ID, ActionID: card.Card.Recommend, ExpectedStateHash: card.StateHash,
	}); err != nil {
		t.Fatal(err)
	}
	s.decisions.Deliver(ctx)
	workerReportedDone(t, s, task.ID)
	if reply, err := runJSON(t, s, root.Origin, "task_review", acceptEveryCriterion(task)); err != nil || !strings.Contains(reply, "accepted and closed") {
		t.Fatalf("Main could not accept after the owner answered: %q, %v", reply, err)
	}
}

func TestOwnerReworkQuestionSurvivesMainHandover(t *testing.T) {
	s, f, task := newSupervisedServiceOn(t, todoTestDB(t))
	holdDigests(s)
	f.setSessions("box", workerRow(task.Agents[0], proto.StatusIdle, time.Now()))
	ctx := t.Context()
	if _, _, err := s.updateSupervision(ctx, task.ID, func(v *Supervision) bool { v.Round = 10; return true }); err != nil {
		t.Fatal(err)
	}
	reviewTask(t, s, task.ID, reworkVerb("Recheck the integration"))
	before := storedReworkLedger(t, s, task.ID).Escalation
	setSettings(t, s, func(cfg *Settings) { cfg.Main = "conv2" })
	f.setSessions("server", proto.Session{MachineID: "server", SessionID: "conv2", Assistant: true, Status: proto.StatusIdle})
	if !s.handOverTask(ctx, todoNow(s, task.ID), "conv1", "conv2", func(v *Supervision) bool { return v.Supervisor == "conv1" }) {
		t.Fatal("Main's task was not handed over")
	}
	if v := storedReworkLedger(t, s, task.ID); v.Supervisor != "conv2" || v.Escalation == nil || !v.Escalation.At.Equal(before.At) {
		t.Fatalf("the Main handover lost the pending owner decision: %+v", v)
	}
	if _, err := runJSON(t, s, "conv2", "task_review", acceptEveryCriterion(task)); err == nil {
		t.Fatal("the new Main accepted while the rework question was with the owner")
	}
	cards, err := s.decisions.List(ctx)
	if err != nil || len(cards) != 1 {
		t.Fatalf("owner's rework decision: %+v, %v", cards, err)
	}
	card := cards[0]
	if _, err := s.decisions.Resolve(ctx, decisions.ResolveRequest{
		ID: card.ID, ActionID: card.Card.Recommend, ExpectedStateHash: card.StateHash,
	}); err != nil {
		t.Fatal(err)
	}
	s.decisions.Deliver(ctx)
	if v := storedReworkLedger(t, s, task.ID); v.Round != 10 || v.Control.ReworkLimit != 20 || v.Escalation != nil {
		t.Fatalf("the original approval did not apply after handover: %+v", v)
	}
}

func TestReworkReadsLegacyReviewsWithoutReclassifyingOrRewritingKinds(t *testing.T) {
	row := managerstore.TodoSupervisionRow{Round: 3, Reviews: json.RawMessage(`[
		{"verdict":"rework","round":1,"note":"First gap","rework_kind":"repeated_error","stalled_rework_rounds":1},
		{"verdict":"rework","round":2,"note":"Second gap","rework_kind":"external_input","stalled_rework_rounds":1},
		{"verdict":"rework","round":3,"note":"Latest gap","rework_kind":"substantive_new"}
	]`)}
	v := supervisionFromRow(row)
	if v.Round != 3 || len(v.Reviews) != 3 || v.LastReview().Round != 3 || v.LastReview().Note != "Latest gap" {
		t.Fatalf("legacy ledger: %+v", v)
	}
	if raw := string(v.Row("todo_1").Reviews); strings.Contains(raw, "rework_kind") || strings.Contains(raw, "stalled_rework_rounds") {
		t.Fatalf("rewritten legacy counters: %s", raw)
	}
}

func TestReworkDoesNotReplaceTheFiveNoOpSupervisorBreaker(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	task := Todo{Supervision: &Supervision{Round: 3, Reviews: []TaskReview{{At: at, Verdict: reviewRework, Round: 3}}}}
	workers := func() []proto.Session { return nil }
	for i := 1; i <= 5; i++ {
		now := at.Add(time.Duration(i) * time.Minute)
		task.Supervision.Runs = append(task.Supervision.Runs, SupervisionRun{At: now, Summary: supervision.RunSummary{Action: supervision.NoEffect}})
		if since, stopped := supervisionStopped(task, now, workers); stopped != (i == 5) || stopped && !since.Equal(now) {
			t.Fatalf("after %d no-ops, stopped %v at %v", i, stopped, since)
		}
	}
}

func TestAcceptedTaskReworkReopensWithTheOriginalAgent(t *testing.T) {
	for _, cause := range []proto.StopCause{"", proto.StopTaskCompleted, proto.StopUser} {
		t.Run(string(cause), func(t *testing.T) {
			st := todoTestDB(t)
			s, f, task := newSupervisedServiceOn(t, st)
			holdDigests(s)
			worker := task.Agents[0]
			row := workerRow(worker, proto.StatusIdle, time.Now())
			f.setSessions("box", row)
			accepted, err := reviewErr(s, task.ID, acceptEveryCriterion(task))
			if err != nil || !strings.Contains(accepted, `agent: "`+task.ID+`"`) {
				t.Fatalf("acceptance did not name its Agent: %q, %v", accepted, err)
			}
			resumed := false
			if cause != "" {
				f.setSessions("box", stoppedWith(worker.SessionID, cause))
				f.answerNode(DeviceSessionStart, func(_ string, raw json.RawMessage) (any, error) {
					var fields map[string]any
					if err := json.Unmarshal(raw, &fields); err != nil {
						return nil, err
					}
					if cause == proto.StopUser {
						return map[string]any{"session": proto.Session{SessionID: "replacement", MachineID: "box", Cwd: row.Cwd, Agent: row.Agent}}, nil
					}
					resumed = fields["resume_session_id"] == worker.SessionID && fields["resume_automatic"] == true &&
						strings.Contains(fmt.Sprint(fields["prompt"]), "Check the revised test evidence")
					return map[string]any{"session": row}, nil
				})
			}
			reply, err := reviewErr(s, task.ID, reworkOneGap(task.ID, "Check the revised test evidence"))
			current, _ := s.todoNow(task.ID)
			if cause == proto.StopUser {
				if err != nil || current.DoneAt != nil || resumed || s.activeTodoOf("box", "replacement") != task.ID ||
					len(current.Agents) != 2 || current.Agents[0].Active() {
					t.Fatalf("owner-stopped Agent must stay stopped with its original link in history: %q, %v, %+v", reply, err, current.Agents)
				}
				return
			}
			if err != nil || !strings.Contains(reply, "Rework round 1") {
				t.Fatalf("rework: %q, %v", reply, err)
			}
			delivered := resumed || len(sendsTo(f, worker.MachineID, worker.SessionID)) == 1
			if current.DoneAt != nil || current.ReopenedAt == nil || s.activeTodoOf(worker.MachineID, worker.SessionID) != task.ID || !delivered {
				t.Fatalf("original task and session did not resume: %+v", current)
			}
			if ledger := storedReworkLedger(t, s, task.ID); ledger.Round != 1 || ledger.LastReview().Verdict != reviewRework {
				t.Fatalf("durable review: %+v", ledger)
			}
		})
	}
}

func TestAcceptedReworkKeepsTaskClosedUntilArchiveRestore(t *testing.T) {
	ft := newFleetTest(t)
	setSettings(t, ft.s, func(v *Settings) { v.Main, v.MainMachineID = "conv1", "mac" })
	done := time.Now().UTC()
	row := agyTestConversationRow(done.Add(-time.Hour))
	row.Archived = true
	row.Capabilities = &proto.SessionCapabilities{Read: true, Send: true}
	ft.sessions("mac", row)
	ft.f.setSessions("mac", row)
	task := Todo{ID: "todo_accepted", Title: "Update the build", Origin: "conv1", DoneAt: &done, DoneBy: managerstore.DoneByReview,
		Supervision: &Supervision{State: reviewAccepted, Supervisor: "conv1", DoneWhen: []string{"Review the build"}},
		Agents:      []TodoAgent{{MachineID: "mac", SessionID: row.SessionID}}}
	putTodo(ft.s, task)
	native := playNativeNode(ft, "mac")
	native.set(func(string) (any, error) { return nil, errors.New("native archive is still in flight") })
	for range 2 {
		_, err := reviewErr(ft.s, task.ID, reworkOneGap(task.ID, "Refresh the results"))
		if err == nil {
			t.Fatal("rework succeeded without a confirmed archive restore")
		}
		current, _ := ft.s.todoNow(task.ID)
		if current.DoneAt == nil || current.Supervision.Round != 0 || len(native.calls()) != 1 {
			t.Fatalf("the refusal reopened the task or skipped restore: %+v, native=%v", current, native.calls())
		}
		// An older inventory cannot override a durable pending restore.
		stale := row
		stale.Archived = false
		ft.d.setSessions("mac", []proto.Session{stale})
	}
	raw := json.RawMessage(`{"session_id":"agy-11111111-2222-4333-8444-555555555555","client_msg_id":"unseen"}`)
	restore, release, err := ft.s.AdmitAgentInput(t.Context(), "mac", proto.MethodSessionSendUnseen, raw)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := restore(t.Context()); err == nil {
		t.Fatal("an unseen-input retry bypassed a pending restore")
	}
}

func TestReworkRetrySettlesLiveReceiptBeforeAnotherMember(t *testing.T) {
	for _, state := range []proto.SessionEchoState{proto.EchoSeen, proto.EchoKnownUnseen} {
		t.Run(string(state), func(t *testing.T) {
			s, f, task := memberRequest(t)
			holdDigests(s)
			m := joinMember(t, s, f, task, map[string]any{"title": "Other part"})
			requestTestIdle(t, s)
			memberStates(s, f, map[string]string{firstAgent: proto.StateIdle, m.SessionID: proto.StateIdle})
			rework := func(member string) error {
				args := reworkOneGap(task.ID, "Verify the missing assertion")
				args["rework"].(map[string]any)["member"] = member
				_, err := reviewErr(s, task.ID, args)
				return err
			}
			failSends(f, nodeUnconfirmed)
			if err := rework(firstAgent); err == nil {
				t.Fatal("lost reply was confirmed")
			}
			v := todoNow(s, task.ID).Supervision
			h := v.LastReview().Handoff
			if err := rework(m.SessionID); err == nil {
				t.Fatal("another member displaced a pending delivery")
			}
			if latest := todoNow(s, task.ID).Supervision; latest.Round != 0 || len(latest.Reviews) != 1 || latest.LastReview().Handoff.ID != h.ID {
				t.Fatalf("overwritten rework: %+v", latest.LastReview())
			}
			f.answerNode(proto.MethodSessionEchoStatus, func(_ string, _ json.RawMessage) (any, error) { return proto.SessionEchoStatus{State: state}, nil })
			unseen := 0
			f.answerNode(proto.MethodSessionSendUnseen, func(_ string, raw json.RawMessage) (any, error) {
				var p proto.SessionEchoParams
				if err := json.Unmarshal(raw, &p); err != nil {
					return nil, err
				}
				if p.SessionID != firstAgent || p.ClientMsgID != h.ID {
					return nil, fmt.Errorf("wrong retry: %+v", p)
				}
				unseen++
				return struct{}{}, nil
			})
			before := sessionSends(f)
			if err := rework(firstAgent); err != nil {
				t.Fatal(err)
			}
			if state == proto.EchoSeen && (sessionSends(f) != before || unseen != 0) || state == proto.EchoKnownUnseen && unseen != 1 {
				t.Fatalf("ordinary attempts %d, send-unseen %d", sessionSends(f)-before, unseen)
			}
			failSends(f, nil)
			if err := rework(m.SessionID); err != nil {
				t.Fatal(err)
			}
			if got := todoNow(s, task.ID).Supervision; got.Round != 2 || len(got.Reviews) != 2 || got.Reviews[0].Handoff.ID != h.ID || got.LastReview().Handoff.Session != m.SessionID {
				t.Fatalf("member rounds: %+v", got.Reviews)
			}
		})
	}
}

func TestReworkRetryFollowsMainHandover(t *testing.T) {
	s, f, task := newSupervisedServiceOn(t, todoTestDB(t))
	holdDigests(s)
	f.setSessions("box", workerRow(task.Agents[0], proto.StatusIdle, time.Now()))
	args := reworkOneGap(task.ID, "Check the result")
	failSends(f, nodeRefused)
	if _, err := reviewErr(s, task.ID, args); err == nil {
		t.Fatal("worker refused the input")
	}
	intent := storedReworkLedger(t, s, task.ID).LastReview().Handoff.ID
	setSettings(t, s, func(cfg *Settings) { cfg.Main = "conv2" })
	f.setSessions("server", proto.Session{MachineID: "server", SessionID: "conv2", Assistant: true, Status: proto.StatusIdle})
	if !s.handOverTask(t.Context(), todoNow(s, task.ID), "conv1", "conv2", func(v *Supervision) bool { return v.Supervisor == "conv1" }) {
		t.Fatal("handover failed")
	}
	failSends(f, nil)
	if _, err := runJSON(t, s, "conv2", "task_review", args); err != nil {
		t.Fatal(err)
	}
	v := storedReworkLedger(t, s, task.ID)
	if len(v.Reviews) != 1 || v.Round != 1 || v.LastReview().Reviewer != "conv1" || v.LastReview().Handoff.ID != intent || len(f.sentToAgents()) != 1 {
		t.Fatalf("lost original delivery: %+v", v.Reviews)
	}
}

type reworkCleanupFailure struct{ *writeFailStore }

func (reworkCleanupFailure) EndTaskSeatLaunch(context.Context, managerstore.TaskSeatLaunch) error {
	return errors.New("cleanup interrupted")
}

func TestReworkReceiptOutlivesBookkeepingFailure(t *testing.T) {
	for _, replace := range []bool{false, true} {
		t.Run(fmt.Sprintf("replacement=%v", replace), func(t *testing.T) {
			st := reworkCleanupFailure{&writeFailStore{Store: todoTestDB(t)}}
			s, f, task := newSupervisedServiceOn(t, st)
			holdDigests(s)
			requestTestIdle(t, s)
			row := workerRow(task.Agents[0], proto.StatusIdle, time.Now())
			if replace {
				row.Status, row.Launcher, row.Agent = proto.StatusOffline, "codex", "codex"
				row.Capabilities = &proto.SessionCapabilities{StopCause: proto.StopUser}
			}
			f.setSessions("box", row)
			st.failRouted.Store(true)
			reply, err := reviewErr(s, task.ID, reworkOneGap(task.ID, "Verify the report"))
			v := storedReworkLedger(t, s, task.ID)
			if err != nil || !strings.Contains(reply, "Rework round 1") || v.Round != 1 || len(v.Reviews) != 1 {
				t.Fatalf("confirmed delivery reported as retryable: %q %v, ledger %+v", reply, err, v.Reviews)
			}
		})
	}
}
