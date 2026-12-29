package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/taskleader"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestTodoGetShowsOnlyCurrentOwnerDecisionsFromAncestors(t *testing.T) {
	ctx := t.Context()
	s, f, _ := policyMain(t)
	root, lead := seatDispatchSupervisor(t, s, f, "")
	topic := createRequestAndPiece(t, s, root.Origin, "Topic", "", root.ID, nil)
	piece := createRequestAndPiece(t, s, root.Origin, "Piece", "", topic.ID, nil)
	other := createRequestAndPiece(t, s, root.Origin, "Sibling", "", root.ID, nil)
	at := time.Now()
	for i, row := range []managerstore.TodoDecisionRow{
		{ID: "old", TodoID: root.ID, Source: managerstore.DecisionManual, Choice: "Hold rollout"},
		{ID: "current", TodoID: root.ID, Source: managerstore.DecisionCard, Choice: "Proceed once", SupersedesID: "old"},
		{ID: "topic", TodoID: topic.ID, Source: managerstore.DecisionThread, Choice: "Use region one"},
		{ID: "worker", TodoID: topic.ID, Source: managerstore.DecisionAgent, Choice: "Agent guess"},
		{ID: "other", TodoID: other.ID, Source: managerstore.DecisionManual, Choice: "Private sibling"},
		{ID: "local", TodoID: piece.ID, Source: managerstore.DecisionAgent, Choice: "Local decision"},
	} {
		row.CreatedAt = at.Add(time.Duration(i) * time.Second)
		if _, err := s.todoDB().InsertTodoDecision(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	handoff := s.todoHandoffDecisionsContext(ctx, piece.ID)
	if !strings.Contains(handoff, "Proceed once") || !strings.Contains(handoff, "Use region one") || strings.Contains(handoff, "Agent guess") {
		t.Fatalf("worker handoff: %s", handoff)
	}
	result := leadCall(s, lead, "todo_get", map[string]any{"id": piece.ID})
	text := resultText(result)
	if result.IsError {
		t.Fatal(text)
	}
	for _, want := range []string{"owner decisions in force on parent tasks:", "Proceed once", "Use region one", "Local decision"} {
		if strings.Count(text, want) != 1 {
			t.Errorf("missing or duplicate %q: %s", want, text)
		}
	}
	for _, hidden := range []string{"Hold rollout", "Private sibling", "Agent guess"} {
		if strings.Contains(text, hidden) {
			t.Errorf("unexpected %q: %s", hidden, text)
		}
	}
}

func TestRolloutConfirmationInOneSupervisorTurnWithoutMain(t *testing.T) {
	ctx := t.Context()
	s, f, _ := policyMain(t)
	root, lead := seatDispatchSupervisor(t, s, f, "")
	_, err := s.todoDB().InsertTodoDecision(ctx, managerstore.TodoDecisionRow{ID: "answer", TodoID: root.ID, Source: managerstore.DecisionManual, Question: "Release?", Choice: "Confirm once", CreatedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	freezeDigestTimers(ctx, s)
	before := len(f.noticesTo("conv1"))
	plan := leadCall(s, lead, "task_plan", briefTask(map[string]any{"title": "Confirmation", "prompt": "Confirm the approved rollout", "done_when": []string{"Confirmed once"}}))
	if plan.IsError {
		t.Fatal(resultText(plan))
	}
	id := workReceipt(t, "task_plan", plan).TodoIDs[0]
	requestTestIdle(t, s)
	piece := todoNow(s, id)
	if len(piece.Agents) != 1 || piece.Agents[0].SessionID != "s1" {
		t.Fatalf("worker: %+v %s", piece.Agents, piece.StartError)
	}
	get := leadCall(s, lead, "todo_get", map[string]any{"id": id})
	if get.IsError || !strings.Contains(resultText(get), "Confirm once") {
		t.Fatal(resultText(get))
	}
	agentTurn(s, f, proto.StatusDone, "Confirmed once", 0)
	turnsQuiet(t, s, id)
	f.setSessions("box", workerRow(lead, proto.StatusIdle, time.Now()), workerRow(piece.Agents[0], proto.StatusDone, time.Now()))
	s.sendDigest(ctx)
	leadAccepts(t, s, lead, id)
	s.sendDigest(ctx)
	view, _, found, err := s.viewedTodoRuns(ctx, id)
	if err != nil || !found || view.DoneAt == nil || view.AwaitingMain() || view.Supervision.LastReview().Verdict != reviewAccepted {
		t.Fatalf("piece view: %+v %v", view.Supervision, err)
	}
	if todoNow(s, root.ID).DoneAt != nil || len(f.noticesTo("conv1")) != before {
		t.Fatalf("Main interrupted: %q", f.noticesTo("conv1")[before:])
	}
	rows, err := s.feedByRef(ctx, id, []string{feedReview}, 1)
	if err != nil || len(rows) != 1 {
		t.Fatalf("review feed: %v %v", rows, err)
	}
	next := leadCall(s, lead, "task_plan", supervisorPlanArgs("Observe rollout"))
	if next.IsError {
		t.Fatal(resultText(next))
	}
	requestTestIdle(t, s)
}

func TestExternalPieceChangeSurvivesRestartAndWakesOnce(t *testing.T) {
	for _, restart := range []bool{false, true} {
		name := "after turn"
		if restart {
			name = "across manager restart"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			store := todoTestDB(t)
			s, f, root, parts := seatRequest(t, store, "Confirm", "Observe")
			_, lead := attach(t, s, f, root.ID)
			freezeDigestTimers(ctx, s)
			id := parts[0].ID
			for _, done := range []bool{true, false} {
				n := len(sendsTo(f, lead.MachineID, lead.SessionID))
				f.setSessions("box", workerRow(lead, proto.StatusIdle, time.Now()))
				if _, err := s.editTodo(ctx, id, managerstore.TodoEdit{Done: &done}); err != nil {
					t.Fatal(err)
				}
				if restart {
					if len(storedSupervisePending(t, s)) == 0 {
						t.Fatal("handoff missing from durable outbox")
					}
					s = newServiceOn(t, f, store)
					freezeDigestTimers(ctx, s)
					if err := s.ensureTodosLoaded(ctx); err != nil {
						t.Fatal(err)
					}
					s.restoreSupervisePending(ctx)
				}
				s.sendDigest(ctx)
				s.sendDigest(ctx)
				got := sendsTo(f, lead.MachineID, lead.SessionID)[n:]
				if len(got) != 1 || !hasSignal(got[0], "accepted") || !strings.Contains(got[0], id) {
					t.Fatalf("done=%v messages=%q", done, got)
				}
			}
		})
	}
}

func TestSupervisorReplacesOnlyItsOwnOpenPiece(t *testing.T) {
	s, f, _ := policyMain(t)
	root, lead := seatDispatchSupervisor(t, s, f, "")
	old := createRequestAndPiece(t, s, root.Origin, "Previous", "", root.ID, nil)
	res := leadCall(s, lead, "task_plan", briefTask(map[string]any{"title": "Replacement", "supersedes": old.ID}))
	if res.IsError {
		t.Fatal(resultText(res))
	}
	requestTestIdle(t, s)
	id := workReceipt(t, "task_plan", res).TodoIDs[0]
	if todoNow(s, old.ID).DoneBy != managerstore.DoneBySuperseded || todoNow(s, id).PartOf != root.ID || s.successorOf(old.ID) != id {
		t.Fatal("replacement left the tree")
	}
}

func TestRunningSessionsIgnoreRetiredPlanFieldsAndOldNodesGetEmptyCommands(t *testing.T) {
	ctx := t.Context()
	s, _, _ := policyMain(t)
	res, err := runJSON(t, s, "conv1", "task_plan", briefTask(map[string]any{"effects": []string{"custom"}, "phase": "effect"}))
	if err != nil || strings.Contains(res, "phase effect") {
		t.Fatalf("legacy call: %s %v", res, err)
	}
	requestTestIdle(t, s)
	p := dispatchedFeedPlan(t, s, "conv1")
	data, err := json.Marshal(p.Tasks[0])
	if err != nil || strings.Contains(string(data), `"effects"`) || p.Tasks[0].Phase != "" {
		t.Fatalf("old declaration affected new plan: %s %v", data, err)
	}
	fleet := newFleetTest(t)
	for method, want := range map[string]string{"effect.commands": `{"commands":[]}`, "effect.check": `{"allow":true}`} {
		reply, ok, err := fleet.s.nodeRequest(ctx, "mac", method, json.RawMessage(`{}`))
		raw, _ := json.Marshal(reply)
		if err != nil || !ok || string(raw) != want {
			t.Fatalf("%s: %s %v", method, raw, err)
		}
	}
}

func TestReadyAndFailedStartsGoToCurrentPlanner(t *testing.T) {
	s, f, settings := policyMain(t)
	root, lead := seatDispatchSupervisor(t, s, f, "")
	piece := createRequestAndPiece(t, s, root.Origin, "Check", "", root.ID, nil)
	check := func(want string) {
		t.Helper()
		for _, signal := range []superviseSignal{{Kind: sigTodoReady}, {Kind: sigWorkerFault, FaultKind: "start_unknown"}, {Kind: sigWorkerFault, FaultKind: "start_failed"}} {
			signal.Todo, signal.To = piece.ID, "conv1"
			g := s.currentSupervisorSignal(signal)
			if g.id() != signal.id() {
				t.Fatalf("routing changed the retraction key: %s -> %s", signal.id(), g.id())
			}
			if g.To != want {
				t.Fatalf("%s %s: got %q, want %q", signal.Kind, signal.FaultKind, g.To, want)
			}
			_, dest, attached := s.supervisorRoute(g)
			if (attached && dest == taskleader.ToSupervisor) != s.isLeaderRef(want) {
				t.Fatalf("delivery did not match planner: %+v", g)
			}
		}
	}
	check(leaderRef(lead.MachineID, lead.SessionID))
	setSettings(t, s, func(v *Settings) {
		v.DispatchPolicy = &DispatchPolicy{Rules: []DispatchRule{{ConversationClass: dispatchClassOther, Deny: []string{dispatchActionTaskPlan}}}}
	})
	check("conv1")
	setSettings(t, s, func(v *Settings) { v.Main = "" })
	check("")
	setSettings(t, s, func(v *Settings) { v.Main = "conv1"; v.DispatchPolicy = nil })
	if res := settings(setPolicy(`{"version":1,"roles":{"supervisor":{"deny":["task_plan"]}}}`)); res.IsError {
		t.Fatal(resultText(res))
	}
	check("conv1")
}

func TestSupervisorCannotSupersedeTheParentOrAnOwnerHold(t *testing.T) {
	s, f, _ := policyMain(t)
	root, lead := seatDispatchSupervisor(t, s, f, "")
	topic := createRequestAndPiece(t, s, root.Origin, "Topic", "", root.ID, nil)
	held := createRequestAndPiece(t, s, root.Origin, "Reserved", "", topic.ID, nil)
	reservePiece(s, held.ID)
	leaf := createRequestAndPiece(t, s, root.Origin, "Previous", "", topic.ID, nil)
	if res := leadCall(s, lead, "task_plan", briefTask(map[string]any{"todo_id": leaf.ID, "supersedes": topic.ID})); !res.IsError || !strings.Contains(resultText(res), "supersedes") || todoNow(s, topic.ID).DoneAt != nil {
		t.Fatal(resultText(res))
	}
	for _, id := range []string{topic.ID, held.ID} {
		in := briefTask(map[string]any{"supersedes": id})
		in["part_of"] = topic.ID
		before := todoCount(s)
		res := leadCall(s, lead, "task_plan", in)
		if !res.IsError || !strings.Contains(resultText(res), "supersedes") || todoCount(s) != before || todoNow(s, id).DoneAt != nil {
			t.Fatalf("replacement escaped scope: %s", resultText(res))
		}
	}
}

func TestSupervisorClosesAnInheritedTopicAfterItsWorkers(t *testing.T) {
	s, f, _ := policyMain(t)
	root, lead := seatDispatchSupervisor(t, s, f, "")
	input := supervisorPlanArgs("Package")
	input["group"] = "Verification"
	res := leadCall(s, lead, "task_plan", input)
	if res.IsError {
		t.Fatal(resultText(res))
	}
	requestTestIdle(t, s)
	id := workReceipt(t, "task_plan", res).TodoIDs[0]
	topic := todoNow(s, todoNow(s, id).PartOf)
	if res := leadCall(s, lead, "task_review", acceptEveryCriterion(topic)); !res.IsError {
		t.Fatal("closed over an open child")
	}
	leadAccepts(t, s, lead, id)
	leadAccepts(t, s, lead, topic.ID)
	if todoNow(s, topic.ID).DoneBy != managerstore.DoneByReview || todoNow(s, root.ID).DoneAt != nil {
		t.Fatal("topic did not close independently")
	}
}

func TestSupervisorReplacementKeepsRoomPermissions(t *testing.T) {
	s, f, _ := policyMain(t)
	root, lead := seatDispatchSupervisor(t, s, f, "")
	old := createRequestAndPiece(t, s, root.Origin, "Guarded", "", root.ID, nil)
	plan := saveStoredPlan(t, s, root.Origin, PlanTask{TodoID: old.ID, Guarded: true})
	e := s.todos.Edit()
	e.Item(old.ID).PlanID = plan
	e.Close()
	res := leadCall(s, lead, "task_plan", briefTask(map[string]any{"supersedes": old.ID}))
	if res.IsError {
		t.Fatal(resultText(res))
	}
	requestTestIdle(t, s)
	if starts := f.started(); len(starts) != 1 || starts[0]["permission_mode"] != proto.ModeDefault {
		t.Fatalf("unguarded replacement: %+v", starts)
	}
}

func TestPendingHandoffsUpgradeWithoutLosingTheirRecipient(t *testing.T) {
	s, f, root, parts := seatRequest(t, todoTestDB(t), "Check", "Next")
	_, lead := attach(t, s, f, root.ID)
	freezeDigestTimers(t.Context(), s)
	if _, err := s.editTodo(t.Context(), parts[0].ID, managerstore.TodoEdit{Done: new(true)}); err != nil {
		t.Fatal(err)
	}
	change := superviseSignal{Kind: "main_reviewed", Todo: root.ID, ReviewedTodo: parts[0].ID, To: leaderRef(lead.MachineID, lead.SessionID), Key: pieceChangeKey(todoNow(s, parts[0].ID))}
	raw := mustJSON([]superviseSignal{change, {Kind: sigMainCloseout, Todo: parts[1].ID}})
	var signals []superviseSignal
	if err := json.Unmarshal(raw, &signals); err != nil {
		t.Fatal(err)
	}
	if g := s.currentSupervisorSignal(signals[0]); g.Kind != sigAccepted || g.To != change.To || !g.Deliverable() {
		t.Fatalf("lost handoff: %+v", g)
	}
	if g := s.currentSupervisorSignal(signals[1]); !g.SupervisorUp || g.To == change.To {
		t.Fatalf("lost Main closeout: %+v", g)
	}
}

func TestSupervisorReopeningItsPieceDoesNotNotifyItself(t *testing.T) {
	s, f, _ := policyMain(t)
	root, lead := seatDispatchSupervisor(t, s, f, "")
	freezeDigestTimers(t.Context(), s)
	res := leadCall(s, lead, "task_plan", supervisorPlanArgs("Initial"))
	if res.IsError {
		t.Fatal(resultText(res))
	}
	requestTestIdle(t, s)
	id := workReceipt(t, "task_plan", res).TodoIDs[0]
	leadAccepts(t, s, lead, id)
	f.setSessions("box", workerRow(lead, proto.StatusIdle, time.Now()), workerRow(todoNow(s, id).Agents[0], proto.StatusDone, time.Now()))
	res = leadCall(s, lead, "task_plan", briefTask(map[string]any{"todo_id": id, "title": "Follow-up", "agent": "new: next round"}))
	if res.IsError {
		t.Fatal(resultText(res))
	}
	requestTestIdle(t, s)
	if todoNow(s, id).DoneAt != nil {
		t.Fatal("did not reopen")
	}
	for _, g := range storedSupervisePending(t, s) {
		if g.Todo == root.ID && g.Kind == sigAccepted {
			t.Fatalf("self wake: %+v", g)
		}
	}
}

func TestWorkerStartInheritsGoalDecisionsOnce(t *testing.T) {
	ctx := t.Context()
	s, f, root, _ := seatRequest(t, todoTestDB(t))
	topic := createRequestAndPiece(t, s, "conv1", "Topic", "", root.ID, nil)
	piece := createRequestAndPiece(t, s, "conv1", "Check", "", topic.ID, nil)
	for _, d := range []managerstore.TodoDecisionRow{
		{ID: "goal", TodoID: root.ID, Source: managerstore.DecisionCard, Question: "Publish?", Choice: "Approve one confirmation"},
		{ID: "parent", TodoID: topic.ID, Source: managerstore.DecisionManual, Question: "Region?", Choice: "Select the west region"},
		{ID: "local", TodoID: piece.ID, Source: managerstore.DecisionManual, Question: "Region?", Choice: "Select the west region"},
		{ID: "agent", TodoID: root.ID, Source: managerstore.DecisionAgent, Question: "Agent guess", Choice: "Keep this private"},
	} {
		d.CreatedAt = time.Now()
		if _, err := s.todoDB().InsertTodoDecision(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := runJSON(t, s, "conv1", "task_plan", briefTask(map[string]any{"title": "Inspect", "todo_id": piece.ID})); err != nil {
		t.Fatal(err)
	}
	requestTestIdle(t, s)
	starts := f.started()
	if len(starts) != 1 {
		t.Fatalf("starts: %v", starts)
	}
	prompt, _ := starts[0]["prompt"].(string)
	get, err := s.toolTodoGet(ctx, "server", "conv1", mustJSON(map[string]any{"id": piece.ID}))
	if err != nil {
		t.Fatal(err)
	}
	brief, err := s.toolTodoGet(ctx, "server", "conv1", mustJSON(map[string]any{"id": piece.ID, "brief": true}))
	if err != nil {
		t.Fatal(err)
	}
	for i := range 6 {
		id := fmt.Sprintf("later%d", i)
		if _, err := s.todoDB().InsertTodoDecision(ctx, managerstore.TodoDecisionRow{ID: id, TodoID: piece.ID, Source: managerstore.DecisionAgent, Question: id, Choice: "Other", CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	compact, err := s.toolTodoGet(ctx, "server", "conv1", mustJSON(map[string]any{"id": piece.ID}))
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{prompt, get, brief, compact} {
		if strings.Count(text, "Approve one confirmation") != 1 || strings.Count(text, "Select the west region") != 1 || strings.Contains(text, "Keep this private") {
			t.Fatalf("inherited decisions: %s", text)
		}
	}
}

func TestRoomGroupingGoalKeepsNewSupervisorWorkGuarded(t *testing.T) {
	s, f, _ := policyMain(t)
	root, lead := seatDispatchSupervisor(t, s, f, "")
	s.originSet(t.Context(), "server", root.Origin, OriginRoom, "", "")
	res := leadCall(s, lead, "task_plan", supervisorPlanArgs("Observe"))
	if res.IsError {
		t.Fatal(resultText(res))
	}
	requestTestIdle(t, s)
	if starts := f.started(); len(starts) != 1 || starts[0]["permission_mode"] != proto.ModeDefault {
		t.Fatalf("room guard missing: %+v", starts)
	}
}

func TestMainClosingReservedTopicReturnsToSameSupervisor(t *testing.T) {
	s, f, _ := policyMain(t)
	root, lead := seatDispatchSupervisor(t, s, f, "")
	freezeDigestTimers(t.Context(), s)
	input := supervisorPlanArgs("Package")
	input["group"] = "Verification"
	res := leadCall(s, lead, "task_plan", input)
	if res.IsError {
		t.Fatal(resultText(res))
	}
	requestTestIdle(t, s)
	id := workReceipt(t, "task_plan", res).TodoIDs[0]
	topic := todoNow(s, id).PartOf
	createRequestAndPiece(t, s, root.Origin, "Another piece", "", root.ID, nil)
	reservePiece(s, topic)
	leadAccepts(t, s, lead, id)
	leadAccepts(t, s, lead, topic)
	if !todoNow(s, topic).AwaitingMain() {
		t.Fatal("reserved topic closed")
	}
	mainAcceptsVerified(t, s, topic)
	s.sendDigest(t.Context())
	if got := sendsTo(f, lead.MachineID, lead.SessionID); !strings.Contains(strings.Join(got, "\n"), topic) {
		t.Fatalf("missing topic handoff: %q", got)
	}
}

type missingParentDecision struct {
	*managerstore.Store
	missing string
}

func (st *missingParentDecision) ListTodoDecisions(ctx context.Context, id string, all bool) ([]managerstore.TodoDecisionRow, error) {
	if id == st.missing {
		return nil, errors.New("parent read unavailable")
	}
	return st.Store.ListTodoDecisions(ctx, id, all)
}

func TestDecisionReadFailurePreservesOtherHandoffAnswers(t *testing.T) {
	st := &missingParentDecision{Store: todoTestDB(t)}
	s, _, root, _ := seatRequest(t, st)
	parent := createRequestAndPiece(t, s, "conv1", "Topic", "", root.ID, nil)
	piece := createRequestAndPiece(t, s, "conv1", "Check", "", parent.ID, nil)
	st.missing = parent.ID
	for _, id := range []string{root.ID, piece.ID} {
		if _, err := st.InsertTodoDecision(t.Context(), managerstore.TodoDecisionRow{ID: "decision" + id, TodoID: id, Source: managerstore.DecisionManual, Question: "Scope", Choice: "Decision for " + id, CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	text := s.todoHandoffDecisionsContext(t.Context(), piece.ID)
	for _, id := range []string{root.ID, piece.ID} {
		if !strings.Contains(text, "Decision for "+id) {
			t.Fatal(text)
		}
	}
}
