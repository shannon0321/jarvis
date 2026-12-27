package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/uplink"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/dialogwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// escalatingLeader is a supervisor Agent (box/s1) on a stored to-do with one worker, whose originating conversation is
// listed, so its reports reach it.
func escalatingLeader(t *testing.T) (*Service, *fakeHub, Todo, Todo) {
	t.Helper()
	return escalatingLeaderOn(t, todoTestDB(t))
}

func escalatingLeaderOn(t *testing.T, store Store) (*Service, *fakeHub, Todo, Todo) {
	t.Helper()
	s, f := newQuietServiceOn(t, store)
	root := startTaskLeader(t, s, f)
	worker := planWorker(t, s, f, nil)
	holdDigests(s)
	f.setSessions("server", proto.Session{SessionID: root.Origin, MachineID: "server", Assistant: true, Status: proto.StatusIdle})
	return s, f, root, worker
}

// escalate is the supervisor's report_to_supervisor of kind with text, about the request it sits on.
func escalate(t *testing.T, s *Service, kind, text string) {
	t.Helper()
	root, _, _ := s.leaderTask(t.Context(), "box", "s1")
	if res := leaderCall(s, "report_to_supervisor", map[string]any{"kind": kind, "text": text, "todo_id": root.ID}); res.IsError {
		t.Fatalf("report %s: %s", kind, resultText(res))
	}
}

// leaderWaitOn is the supervisor's task_review wait on to-do id.
func leaderWaitOn(s *Service, id string) proto.ToolResult {
	until := time.Now().Add(18 * time.Hour).UTC().Truncate(time.Second).Format(time.RFC3339)
	return leaderCall(s, "task_review", withTodo(id, waitTaskArgs("Main confirms the go-live", until, "")))
}

func storedEscalation(t *testing.T, s *Service, id string) map[string]any {
	t.Helper()
	rows, err := s.supervisionDB().ListTodoSupervision(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.TodoID == id {
			var out map[string]any
			_ = json.Unmarshal(r.Escalation, &out)
			if back := supervisionFromRow(r).Escalation; (back == nil) != (out == nil) {
				t.Fatalf("the stored escalation reads back as %+v from %s", back, r.Escalation)
			}
			return out
		}
	}
	t.Fatalf("no stored ledger of %s", id)
	return nil
}

// A supervisor Agent's question to Main is kept on its to-do until Main or the owner answers it, the to-do stays in progress
// for Main to handle, and meanwhile it cannot pass the question off as an outside wait.
func TestASupervisorsQuestionWaitsOnMainUntilAnswered(t *testing.T) {
	s, f, root, worker := escalatingLeader(t)
	a, ok := workerAgent(worker)
	if !ok {
		t.Fatal("missing worker")
	}
	workerReport := s.agentTool(t.Context(), a.MachineID, a.SessionID, "report_to_supervisor",
		json.RawMessage(`{"kind":"blocked","text":"The test environment is unavailable."}`))
	if workerReport.IsError {
		t.Fatalf("worker report: %s", resultText(workerReport))
	}
	workerRows := []proto.Session{{SessionID: a.SessionID, State: proto.StateNeedsYou, AwaitsReply: true}}
	s.projectOwnerAttention(a.MachineID, workerRows, false)
	if workerRows[0].State == proto.StateNeedsYou || len(f.pushed()) != 0 {
		t.Fatalf("worker blocker reached the owner: %+v", workerRows[0])
	}
	text := "Everything is done.\nCan the release proceed on Friday?"
	escalate(t, s, "progress", "Halfway there.")
	if e := todoNow(s, root.ID).Supervision.Escalation; e != nil {
		t.Fatalf("a progress report escalated: %+v", e)
	}
	escalate(t, s, "question", text)
	e := todoNow(s, root.ID).Supervision.Escalation
	if e == nil || e.Kind != "question" || e.Body != text || e.At.IsZero() {
		t.Fatalf("escalation = %+v", e)
	}
	for id, shows := range map[string]bool{root.ID: true, worker.ID: false} { // it holds the request, not its subtask
		if read := leaderCall(s, "todo_get", map[string]any{"id": id}); read.IsError || strings.Contains(resultText(read), text) != shows ||
			strings.Contains(resultText(read), "open_question: open (question), task "+root.ID+", from box/s1 at "+e.At.Format(time.RFC3339Nano)) != shows {
			t.Fatalf("todo_get %s: the blocking question shown want %v: %s", id, shows, resultText(read))
		}
	}
	if got := storedEscalation(t, s, root.ID); got["kind"] != "question" || got["text"] != oneLine(text) || got["body"] != text || got["from"] != "box/s1" || got["at"] == nil {
		t.Fatalf("stored escalation = %v", got)
	}
	b, _ := s.briefOfTodo(root.ID)
	var logged *BriefEvent
	for i := range b.Log {
		if b.Log[i].Kind == briefEventSupervision && b.Log[i].Act == uplink.ActEscalate {
			logged = &b.Log[i]
		}
	}
	if logged == nil || logged.Why != "question" || logged.Change != oneLine(text) || logged.By != leaderRef("box", "s1") {
		t.Fatalf("the to-do's history lacks the escalation: %+v", b.Log)
	}
	listed := listedTodos(t, s)[root.ID]
	view, _ := listed["view"].(map[string]any)
	if view["section"] != assistantwire.TodoListSectionWorking || view["reason"] != assistantwire.TodoReasonPersonaWorking {
		t.Fatalf("the escalated to-do is listed as %v", view)
	}
	if sup, _ := listed["supervision"].(map[string]any); sup["escalation"] == nil {
		t.Fatalf("the list omits the escalation: %v", sup)
	}

	if res := leaderWaitOn(s, worker.ID); res.IsError {
		t.Fatalf("a question about the request held its subtask: %s", resultText(res))
	}

	s.sendDigest(t.Context())
	if len(f.noticesTo(root.Origin)) == 0 || len(f.pushed()) != 0 {
		t.Fatalf("Main reports: %v; owner notifications: %v", f.noticesTo(root.Origin), f.pushed())
	}

	// Main's message is delivered into the supervisor's session: the question is settled, and an outside wait is
	// allowed again.
	sent, err := s.supervisoryAction(withAgentSend(t.Context(), "Approved: go live."), "server", root.Origin, "box", "s1")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.call(sent, "box", DeviceSessionSend, sendParams("s1", "Approved: go live.", false), nil); err != nil {
		t.Fatal(err)
	}
	if e := todoNow(s, root.ID).Supervision.Escalation; e != nil {
		t.Fatalf("Main's answer left the escalation open: %+v", e)
	}
	if len(f.pushed()) != 0 {
		t.Fatalf("an AI answer alerted the owner: %v", f.pushed())
	}
	if got := storedEscalation(t, s, root.ID); got != nil {
		t.Fatalf("Main's answer left the stored escalation: %v", got)
	}
	if res := leaderWaitOn(s, worker.ID); res.IsError {
		t.Fatalf("an outside wait after the answer: %s", resultText(res))
	}

	// The owner writing into the supervisor's session answers it too.
	escalate(t, s, "blocked", "The deploy key is missing.")
	s.recordDirectOwnerInput(assistantwire.UserSpokeParams{MachineID: "box", SessionID: "s1", Text: "I added the key"})
	if e := todoNow(s, root.ID).Supervision.Escalation; e != nil {
		t.Fatalf("the owner's answer left the escalation open: %+v", e)
	}

	// A review of the worker does not answer the supervisor's question about the whole task.
	escalate(t, s, "question", "Ship it on Friday?")
	if res := leaderCall(s, "task_review", withTodo(worker.ID, reworkArgs("Add the release note"))); res.IsError {
		t.Fatalf("rework: %s", resultText(res))
	}
	if e := todoNow(s, root.ID).Supervision.Escalation; e == nil {
		t.Fatal("reworking the worker cleared the parent question")
	}
}

// An accept or close of the escalated to-do itself settles the escalation; a decision the owner records on it, too.
func TestAReviewOrTheOwnersDecisionEndsAnEscalation(t *testing.T) {
	s, _, root, _ := escalatingLeader(t)
	escalate(t, s, "question", "Which region?")
	if _, err := runJSON(t, s, "conv1", "task_review", closeTaskArgsFor(root.ID, "unwanted", "Not needed any more")); err != nil {
		t.Fatal(err)
	}
	if e := todoNow(s, root.ID).Supervision.Escalation; e != nil {
		t.Fatalf("closing the to-do left the escalation open: %+v", e)
	}
}

func TestAcceptKeepsTaskOpenWhileItsSupervisorNeedsADecision(t *testing.T) {
	s, _, root, worker := escalatingLeader(t)
	escalate(t, s, "question", "The design is ready. Should we proceed with implementation?")
	if res := leaderCall(s, "task_review", withTodo(worker.ID, acceptArgs(worker))); res.IsError {
		t.Fatalf("accept the design worker: %s", resultText(res))
	}
	review := func() error {
		_, err := runJSON(t, s, root.Origin, "task_review", withTodo(root.ID, acceptArgs(root)))
		return err
	}
	if err := review(); err == nil || !strings.Contains(err.Error(), "open decision") || !strings.Contains(err.Error(), "agent_send to the supervisor") ||
		strings.Contains(err.Error(), "your question") {
		t.Fatalf("accepted a design that still needs a decision, or told Main what the supervisor should do: %v", err)
	}
	cur := todoNow(s, root.ID)
	if cur.DoneAt != nil || cur.Supervision.Escalation == nil || len(cur.Supervision.Reviews) != 0 {
		t.Fatalf("early acceptance changed the task: done=%v, ledger=%+v", cur.DoneAt, cur.Supervision)
	}
	s.recordDirectOwnerInput(assistantwire.UserSpokeParams{MachineID: "box", SessionID: "s1", Text: "Proceed with the implementation."})
	if err := review(); err != nil {
		t.Fatalf("acceptance after the decision was answered: %v", err)
	}
	if todoNow(s, root.ID).DoneAt == nil {
		t.Fatal("acceptance after the decision did not close the task")
	}
}

type reviewFeedBoundaryStore struct {
	*db.DB
	onReview func()
}

func (s *reviewFeedBoundaryStore) AppendFeed(ctx context.Context, row db.FeedRow) error {
	if row.Kind == feedReview && s.onReview != nil {
		s.onReview()
	}
	return s.DB.AppendFeed(ctx, row)
}

func TestQuestionAdmissionCannotOvertakeAnAcceptedReview(t *testing.T) {
	store := &reviewFeedBoundaryStore{DB: todoTestDB(t)}
	s, _, root, worker := escalatingLeaderOn(t, store)
	if res := leaderCall(s, "task_review", withTodo(worker.ID, acceptArgs(worker))); res.IsError {
		t.Fatalf("accept the design worker: %s", resultText(res))
	}
	question := func() error {
		_, err := s.reportToOrigin(t.Context(), "box", "s1", root.ID, upReportQuestion, "Should we proceed?", nil, time.Now())
		return err
	}
	// The accepted ledger already exists when the feed is published, and the
	// service has not yet written the closed to-do row.
	attempted := false
	var reportErr error
	store.onReview = func() {
		attempted = true
		reportErr = question()
	}
	if _, err := runJSON(t, s, root.Origin, "task_review", withTodo(root.ID, acceptArgs(root))); err != nil {
		t.Fatal(err)
	}
	if !attempted || reportErr == nil {
		t.Fatalf("late question was not refused: attempted=%v, err=%v", attempted, reportErr)
	}
	if cur := todoNow(s, root.ID); cur.DoneAt == nil || storedEscalation(t, s, root.ID) != nil {
		t.Fatal("an unanswered question was recorded across acceptance")
	}
	if err := s.reopenTodo(t.Context(), root.ID); err != nil {
		t.Fatal(err)
	}
	if err := question(); err != nil {
		t.Fatalf("a question after reopening was refused: %v", err)
	}
	if cur := todoNow(s, root.ID); cur.DoneAt != nil || storedEscalation(t, s, root.ID) == nil {
		t.Fatal("the reopened task did not keep the new question")
	}
}

// Supervisory steering stays in the worker conversation.
func TestASupervisorsSendDoesNotRecordTheInstruction(t *testing.T) {
	s, _, _, worker := escalatingLeader(t)
	summary := "Checked the test log: the login test still fails, so it gets the failing case."
	if res := leaderCall(s, "agent_send", map[string]any{"todo_id": worker.ID, "text": "Fix the failing login test first.", "summary": summary}); res.IsError {
		t.Fatalf("agent_send: %s", resultText(res))
	}
	b, _ := s.briefOfTodo(worker.ID)
	for _, e := range b.Log {
		if strings.Contains(e.Change, "failing login test") {
			t.Fatalf("worker instruction appeared in the task brief: %+v", e)
		}
	}
}

// Nobody above a worker can answer its approval, plan or terminal dialog, so its session needs the owner at once.
func TestWorkerApprovalNeedsTheOwnerAtOnce(t *testing.T) {
	for _, kind := range []string{proto.IxPermission, proto.IxPlan, proto.IxScreen} {
		t.Run(kind, func(t *testing.T) {
			s, f, root, worker := escalatingLeader(t)
			a, ok := workerAgent(worker)
			if !ok {
				t.Fatal("missing worker")
			}
			ix := proto.Interaction{ID: "ix_worker_owner", Kind: kind, ToolName: "Bash",
				MachineID: a.MachineID, SessionID: a.SessionID, CreatedAt: time.Now()}
			if kind == proto.IxScreen {
				ix.Dialog = &dialogwire.Dialog{Question: "Choose a profile?", Options: []dialogwire.Option{{Label: "Local"}, {Label: "Remote"}}}
			}
			s.fleet.mu.Lock()
			s.ixMapLocked()[ix.ID] = &pending{ix: ix, done: make(chan proto.Resolution, 1)}
			s.fleet.mu.Unlock()
			s.announce(ix)
			rows := []proto.Session{{MachineID: a.MachineID, SessionID: a.SessionID, State: proto.StateNeedsYou, PendingInteractions: 1}}
			s.projectOwnerAttention(a.MachineID, rows, true)
			if rows[0].State != proto.StateNeedsYou || rows[0].PendingInteractions != 1 {
				t.Fatalf("the worker does not need the owner: %+v", rows[0])
			}
			waitFor(t, "the owner's push", func() bool { return len(f.pushed()) == 1 })
			if got := f.pushed()[0]; got.Interaction == nil || got.Interaction.ID != ix.ID {
				t.Fatalf("wrong card: %+v", got)
			}
			if len(s.waitingCards(worker.ID, "")) != 0 || len(s.heldAsks(worker.ID, root.Origin)) != 0 {
				t.Fatal("a conversation holds a card it cannot answer")
			}
		})
	}
}

func TestWorkerQuestionStaysWithAIUntilMainHandsItToTheOwner(t *testing.T) {
	s, f, root, worker := escalatingLeader(t)
	a, ok := workerAgent(worker)
	if !ok {
		t.Fatal("missing worker")
	}
	ix := askOn("ix_worker_question", "Which region first?", false, "East", "West")
	ix.MachineID, ix.SessionID, ix.CreatedAt = a.MachineID, a.SessionID, time.Now()
	s.fleet.mu.Lock()
	s.ixMapLocked()[ix.ID] = &pending{ix: ix, done: make(chan proto.Resolution, 1)}
	s.fleet.mu.Unlock()
	s.announce(ix)
	row := func() proto.Session {
		rows := []proto.Session{{MachineID: a.MachineID, SessionID: a.SessionID, State: proto.StateNeedsYou, PendingInteractions: 1}}
		s.projectOwnerAttention(a.MachineID, rows, true)
		return rows[0]
	}
	if r := row(); r.State == proto.StateNeedsYou || r.PendingInteractions != 0 || len(f.pushed()) != 0 {
		t.Fatalf("worker card reached the owner before supervisor review: %+v", r)
	}
	args := map[string]any{"todo_id": worker.ID, "reason": "Pick the rollout order", "recommend": "East"}
	if _, err := runJSON(t, s, root.Origin, "ask_escalate", args); err == nil {
		t.Fatal("Main released the worker's card before its supervisor forwarded it")
	}
	if r := row(); r.State == proto.StateNeedsYou || len(f.pushed()) != 0 {
		t.Fatalf("an out-of-order release reached the owner: %+v", r)
	}
	res := leaderCall(s, "ask_escalate", args)
	if res.IsError || !strings.Contains(resultText(res), "main conversation") {
		t.Fatalf("forward: %s", resultText(res))
	}
	if asks := s.heldAsks(worker.ID, root.Origin); len(asks) != 1 || asks[0].ID != ix.ID {
		t.Fatalf("held at Main: %+v", asks)
	}
	if r := row(); r.State == proto.StateNeedsYou || len(f.pushed()) != 0 {
		t.Fatalf("forwarding reached the owner: %+v", r)
	}
	if _, err := runJSON(t, s, root.Origin, "ask_escalate", args); err != nil {
		t.Fatal(err)
	}
	main := []proto.Session{{MachineID: "server", SessionID: root.Origin, State: proto.StateIdle, Assistant: true}}
	s.projectOwnerAttention("server", main, true)
	if !main[0].OwnerNeedsYou || main[0].PendingInteractions != 1 {
		t.Fatalf("Main did not acquire the owner's card: %+v", main[0])
	}
	waitFor(t, "the explicit owner notification", func() bool { return len(f.pushed()) == 1 })
	if pushed := f.pushed()[0]; pushed.Interaction == nil || pushed.Interaction.ID != ix.ID || pushed.SessionID != root.Origin {
		t.Fatalf("wrong card or recipient: %+v", pushed)
	}
}

func TestMainNativeQuestionCreatesAndClearsOwnerAttentionForTheReportedTask(t *testing.T) {
	s, f, root, _ := escalatingLeader(t)
	escalate(t, s, "question", "Choose a rollout")
	s.sendDigest(t.Context())
	if got := s.turns.Todo(root.Origin); got != root.ID {
		t.Fatalf("Main has not received the reported task: %q", got)
	}
	ix := testNativeQuestion(t, "server", root.Origin, "", askUserArgs)
	done := make(chan proto.Resolution, 1)
	go func() {
		answer, err := s.nativeQuestion(t.Context(), ix)
		if err != nil {
			t.Error(err)
		}
		done <- answer
	}()
	waitFor(t, "Main's native question", func() bool { return len(f.pushed()) == 1 })
	mainNeedsYou := func() bool {
		main := []proto.Session{{MachineID: "server", SessionID: root.Origin, State: proto.StateIdle, Assistant: true}}
		s.projectOwnerAttention("server", main, true)
		return main[0].OwnerNeedsYou
	}
	taskSection := func() any { return listedTodos(t, s)[root.ID]["view"].(map[string]any)["section"] }
	if !mainNeedsYou() || taskSection() != assistantwire.TodoListSectionNeedsYou {
		t.Fatalf("Main's question did not reach owner attention: Main=%v section=%v", mainNeedsYou(), taskSection())
	}
	q := ix.Questions[0]
	if err := s.resolveAnswer(t.Context(), ix.ID, proto.Resolution{Answers: map[string]string{q.Question: q.Options[0].Label}}, true, nil, nil); err != nil {
		t.Fatal(err)
	}
	if answer := nativeQuestionResult(t, done); answer.Answers[q.Question] != q.Options[0].Label {
		t.Fatalf("incorrect runtime answer: %+v", answer)
	}
	if mainNeedsYou() || taskSection() == assistantwire.TodoListSectionNeedsYou {
		t.Fatalf("answered question still has owner attention: Main=%v section=%v", mainNeedsYou(), taskSection())
	}
}

func TestUnsupervisedNativeQuestionReachesTheOwnerDirectly(t *testing.T) {
	ft := newFleetTest(t)
	ix := testNativeQuestion(t, "mac", "manual-agent", "", askUserArgs)
	done := startSupervisorQuestion(t, ft, ix)
	card, ok := ft.s.pendingIx(ix.ID)
	if !ok || card.SupervisorPending || card.Delegating {
		t.Fatalf("standalone question was held for a supervisor: %+v", card)
	}
	row := []proto.Session{{MachineID: ix.MachineID, SessionID: ix.SessionID, State: proto.StateNeedsYou, PendingInteractions: 1}}
	ft.s.projectOwnerAttention(ix.MachineID, row, true)
	if row[0].State != proto.StateNeedsYou {
		t.Fatalf("standalone question lost owner attention: %+v", row[0])
	}
	if err := ft.s.resolveAnswer(t.Context(), ix.ID, proto.Resolution{Dismiss: true}, true, nil, nil); err != nil {
		t.Fatal(err)
	}
	nativeQuestionResult(t, done)
}

func TestMainTaskEditsSettleOnlyQuestionsTheyAdvance(t *testing.T) {
	s, _, root, worker := escalatingLeader(t)
	for _, tc := range []struct {
		name, todo string
		fields     map[string]any
		settles    bool
	}{
		{"cosmetic edit", root.ID, map[string]any{"remind": "4h"}, false},
		{"same criteria", root.ID, map[string]any{"done_when": root.Supervision.DoneWhen, "why": "Keep existing criteria"}, false},
		{"another task's notes", worker.ID, map[string]any{"notes": "Keep the login page as it is."}, false},
		{"answer in task notes", root.ID, map[string]any{"notes": "Use the example region for this rollout."}, true},
		{"move the scope forward", root.ID, map[string]any{"done_when": []string{"Verify the example region"}, "effects": []string{}, "why": "The example region was selected"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if e := todoNow(s, root.ID).Supervision.Escalation; e == nil {
				escalate(t, s, "question", "Which region should we use?")
			}
			tc.fields["id"] = tc.todo
			if _, err := runJSON(t, s, "conv1", "todo_update", tc.fields); err != nil {
				t.Fatal(err)
			}
			if got := storedEscalation(t, s, root.ID); (got == nil) != tc.settles {
				t.Fatalf("question after edit: %v; settles %v", got, tc.settles)
			}
		})
	}
	if res := leaderWaitOn(s, worker.ID); res.IsError {
		t.Fatalf("supervisor still cannot wait: %s", resultText(res))
	}
}

func TestMainWorkerInstructionSettlesTheCurrentReport(t *testing.T) {
	s, f, root, worker := escalatingLeader(t)
	agent, _ := workerAgent(worker)
	f.setSessions(agent.MachineID, boxAgent("s1"), boxAgent(agent.SessionID))
	ask := func(text string) {
		t.Helper()
		if res := leaderCall(s, "report_to_supervisor", map[string]any{"kind": "question", "text": text, "todo_id": worker.ID}); res.IsError {
			t.Fatal(resultText(res))
		}
	}
	ask("Which deployment should the worker verify?")
	ctx, err := s.supervisoryAction(withAgentSend(t.Context(), "Verify the staging deployment."), "server", root.Origin, agent.MachineID, agent.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	params := sendParams(agent.SessionID, "Verify the staging deployment.", false)
	if err := s.call(ctx, agent.MachineID, DeviceSessionSend, params, nil); err != nil {
		t.Fatal(err)
	}
	if e := storedEscalation(t, s, worker.ID); e != nil {
		t.Fatalf("the worker received Main's instruction, but the question stayed open: %v", e)
	}

	ask("Which log is authoritative?")
	s.supervisedWriteDelivered(ctx, agent.MachineID, DeviceSessionSend, params)
	if e := storedEscalation(t, s, worker.ID); e["body"] != "Which log is authoritative?" {
		t.Fatalf("an older delivery cleared a newer question: %v", e)
	}
}

func TestReplacingSupervisorClearsPersistedQuestion(t *testing.T) {
	s, f := newQuietServiceOn(t, todoTestDB(t))
	root := startTaskLeader(t, s, f)
	holdDigests(s)
	escalate(t, s, "question", "Should I keep this assignment?")
	next := boxAgent("next-worker")
	f.setSessions("box", boxAgent("s1"), next)
	if _, err := runJSON(t, s, root.Origin, "agent_send", map[string]any{
		"session_id": next.SessionID, "text": "Continue the existing task.",
		"task": map[string]any{"todo_id": root.ID, "replace_leader": "s1"},
	}); err != nil {
		t.Fatal(err)
	}
	if e := storedEscalation(t, s, root.ID); e != nil {
		t.Fatalf("old supervisor's question survived on disk: %v", e)
	}
	until := time.Now().Add(15 * time.Minute).UTC().Format(time.RFC3339)
	if _, err := runJSON(t, s, root.Origin, "task_review", withTodo(root.ID, waitTaskArgs("Wait for CI", until, ""))); err != nil {
		t.Fatalf("old question still blocks wait: %v", err)
	}
}

// While its closeout awaits Main, the supervisor that submitted it cannot ask a question that would block that very
// acceptance: it is told to report progress instead, and Main closes out. Its other reports still go through.
func TestTheCloseoutSupervisorsQuestionIsRefusedWhileMainDecides(t *testing.T) {
	s, _, todo, lead := uplinkRequest(t)
	leadAccepts(t, s, lead, todo.ID)
	res := leadCall(s, lead, "report_to_supervisor", map[string]any{"kind": "question", "text": "Please do the final review."})
	if !res.IsError || !strings.Contains(resultText(res), "question is refused") || !strings.Contains(resultText(res), "kind progress") {
		t.Fatalf("the closeout supervisor's question: %s", resultText(res))
	}
	if e := todoNow(s, todo.ID).Supervision.Escalation; e != nil {
		t.Fatalf("a refused question was kept: %+v", e)
	}
	if res := leadCall(s, lead, "report_to_supervisor", map[string]any{"kind": "progress", "text": "Ready for the final review."}); res.IsError {
		t.Fatalf("progress while Main decides: %s", resultText(res))
	}
	mainAcceptsVerified(t, s, todo.ID)
}

// A genuine question asked before the closeout still blocks acceptance, for the supervisor and for Main, each told what
// it should do; nothing answers it on their behalf.
func TestAGenuineQuestionStillBlocksAcceptanceAndIsNotAnsweredByIt(t *testing.T) {
	s, _, todo, lead := uplinkRequest(t)
	if res := leadCall(s, lead, "report_to_supervisor", map[string]any{"kind": "question", "text": "Which region do we ship to?"}); res.IsError {
		t.Fatalf("question: %s", resultText(res))
	}
	res := leadCall(s, lead, "task_review", acceptEveryCriterion(todoNow(s, todo.ID)))
	if !res.IsError || !strings.Contains(resultText(res), "your question") || !strings.Contains(resultText(res), "wait for it") {
		t.Fatalf("the asker's own submit: %s", resultText(res))
	}
	_, err := runJSON(t, s, "conv1", "task_review", acceptEveryCriterion(todoNow(s, todo.ID)))
	if err == nil || !strings.Contains(err.Error(), "agent_send to the supervisor") {
		t.Fatalf("Main's acceptance: %v", err)
	}
	until := time.Now().Add(18 * time.Hour).UTC().Truncate(time.Second).Format(time.RFC3339)
	_, err = runJSON(t, s, "conv1", "task_review", withTodo(todo.ID, waitTaskArgs("The owner picks a region", until, "")))
	if err == nil || !strings.Contains(err.Error(), "its supervisor Agent's open question") || !strings.Contains(err.Error(), "answer it with agent_send") {
		t.Fatalf("Main's wait on the open question: %v", err)
	}
	if cur := todoNow(s, todo.ID); cur.DoneAt != nil || cur.Supervision.Escalation == nil {
		t.Fatalf("the question was resolved by an acceptance attempt: %+v", cur.Supervision)
	}
}
