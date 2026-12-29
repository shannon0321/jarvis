package assistant

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/askroute"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/dialogwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	supervisorQuestionMain   = "main-conversation"
	supervisorQuestionAgent  = "review-agent"
	supervisorQuestionWorker = "worker-agent"
)

func supervisorQuestionTodo(t *testing.T, ft *fleetTest, source string, inAssistantDir bool) Todo {
	t.Helper()
	ctx := t.Context()
	setSettings(t, ft.s, func(v *Settings) {
		v.MachineID, v.MainMachineID, v.Main = "mac", "mac", supervisorQuestionMain
		v.MainTasksQuiet = new(true)
	})
	ft.f.mu.Lock()
	ft.f.hello.Agents.Delegate.Enabled = new(true)
	ft.f.devices = []Device{{ID: "mac", Name: "Mac", Reachable: true, Online: true}}
	ft.f.mu.Unlock()
	machine, ok := ft.s.fleetMachine("mac")
	if !ok {
		t.Fatal("test machine not found")
	}
	reviewerCwd := "/code/app"
	if inAssistantDir {
		reviewerCwd = machine.assistantCwd()
	}
	rows := []proto.Session{
		{SessionID: supervisorQuestionMain, Cwd: machine.assistantCwd(), Status: proto.StatusIdle},
		{SessionID: supervisorQuestionAgent, Cwd: reviewerCwd, Status: proto.StatusIdle},
		{SessionID: supervisorQuestionWorker, Cwd: "/code/app", Status: proto.StatusIdle},
	}
	ft.sessions("mac", rows...)
	ft.f.setSessions("mac", rows...)
	todo, err := ft.s.createTodo(ctx, "Review the patch", "", supervisorQuestionMain, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := ft.s.superviseTodo(ctx, todo.ID, supervisorQuestionMain, []string{"The patch passes checks"}, 0); err != nil {
		t.Fatal(err)
	}
	for _, i := range []int{1, 2} {
		role := "manual"
		if i == 1 {
			role = source
		}
		row := rows[i]
		if err := ft.s.linkTodoAgentWithSource(ctx, todo.ID, "mac", row.SessionID, "", row.Cwd, "claude", "", role, ""); err != nil {
			t.Fatal(err)
		}
	}
	return todo
}

func startSupervisorQuestion(t *testing.T, ft *fleetTest, ix proto.Interaction) <-chan proto.Resolution {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"interaction": ix})
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan proto.Resolution, 1)
	go func() {
		// A supervisor's turn normally comes from Persona, rather than from an owner send.
		out, handled, err := ft.s.NodeRequest(t.Context(), ix.MachineID, "interaction.create", raw)
		if err != nil || !handled {
			t.Errorf("node question: handled=%v, error=%v", handled, err)
		}
		answer, _ := out.(proto.Resolution)
		result <- answer
	}()
	waitFor(t, "the supervisor question on the owner's apps", func() bool {
		return len(ft.toldOf(assistantwire.EventFleetInteraction)) > 0
	})
	return result
}

func TestQuietSupervisorShowsItsNativeQuestionAlongsideOtherCards(t *testing.T) {
	ft := newFleetTest(t)
	supervisorQuestionTodo(t, ft, sourceLeader, false)
	ix := testNativeQuestion(t, "mac", supervisorQuestionAgent, "", askUserArgs)
	ft.s.fleet.mu.Lock()
	ft.s.fleet.interactions = make(map[string]*pending)
	ft.s.fleet.mu.Unlock()
	show := func(card proto.Interaction) {
		ft.s.fleet.mu.Lock()
		ft.s.fleet.interactions[card.ID] = &pending{ix: card, told: true}
		ft.s.fleet.mu.Unlock()
	}
	show(proto.Interaction{ID: "work_card", MachineID: ix.MachineID, SessionID: ix.SessionID,
		Kind: proto.IxQuestion, ToolName: assistantwire.WorkCardTool})
	row, ok := ft.s.decoratedSession(ix.MachineID, ix.SessionID)
	if !ok || !row.Quiet {
		t.Fatalf("a manager card cleared the supervisor's quiet state: %+v", row)
	}
	show(proto.Interaction{ID: "permission_card", MachineID: ix.MachineID, SessionID: ix.SessionID,
		Kind: proto.IxPermission, ToolName: "Bash"})
	show(ix)
	row, ok = ft.s.decoratedSession(ix.MachineID, ix.SessionID)
	if !ok || row.Quiet || row.State != proto.StateNeedsYou || row.PendingInteractions != 3 {
		t.Fatalf("a concurrent card hid the supervisor's question: %+v", row)
	}
}

type supervisorStandingStore struct {
	*managerstore.Store
	todoReads int
}

func (s *supervisorStandingStore) GetTodo(ctx context.Context, id string) (*managerstore.TodoRow, error) {
	s.todoReads++
	return s.Store.GetTodo(ctx, id)
}

func TestSupervisorQuestionsBypassStandingAuthorizationAndDelegation(t *testing.T) {
	for _, source := range []string{"manual", sourceLeader} {
		t.Run(source, func(t *testing.T) {
			st := &supervisorStandingStore{Store: todoTestDB(t)}
			ft := newFleetTestOn(t, st)
			supervisorQuestionTodo(t, ft, source, false)
			ix := testNativeQuestion(t, "mac", supervisorQuestionAgent, "", askUserArgs)
			if !askroute.StandingCardCandidate(ix) || !asksForInput(ix) {
				t.Fatal("test question is ineligible for standing authorization or delegation")
			}
			if source == "manual" {
				c := proto.Session{SessionID: ix.SessionID, Cwd: "/code/app", Status: proto.StatusIdle}
				c.SetTodoRole(proto.TodoRoleLeader)
				worker := proto.Session{SessionID: supervisorQuestionWorker, Cwd: "/code/app", Status: proto.StatusIdle}
				ft.d.setSessions("mac", []proto.Session{c, worker})
				ft.f.setSessions("mac", c, worker)
			}
			worker := ix
			worker.ID, worker.SessionID = "ix_worker", supervisorQuestionWorker
			ft.s.fleet.mu.Lock()
			ft.s.ixMapLocked()[ix.ID] = &pending{ix: ix}
			ft.s.ixMapLocked()[worker.ID] = &pending{ix: worker}
			ft.s.fleet.mu.Unlock()
			before := st.todoReads
			push := askroute.StandingIntent{Proceed: "Yes", Actions: []string{"push"}}
			if ft.s.approveStandingInteraction(worker, push) || st.todoReads != before+1 {
				t.Fatal("standing authorization did not evaluate the worker's task")
			}
			if ft.s.approveStandingInteraction(ix, push) || st.todoReads != before+1 {
				t.Fatal("standing authorization evaluated the supervisor's question")
			}
		})
	}
}

func TestSupervisorNativeQuestionIsWithdrawnByOwnerChat(t *testing.T) {
	ft := newFleetTest(t)
	supervisorQuestionTodo(t, ft, sourceLeader, false)
	ix := testNativeQuestion(t, "mac", supervisorQuestionAgent, "", askUserArgs)
	done := startSupervisorQuestion(t, ft, ix)
	ft.s.UserSpoke(t.Context(), SessionRef{MachineID: "other", SessionID: ix.SessionID})
	if _, ok := ft.s.pendingIx(ix.ID); !ok {
		t.Fatal("an unrelated chat withdrew the supervisor question")
	}
	ft.s.UserSpoke(t.Context(), SessionRef{MachineID: ix.MachineID, SessionID: ix.SessionID})
	if answer := nativeQuestionResult(t, done); !answer.Dismiss || answer.Reason != proto.DismissedInChat ||
		answer.Message != prompts.RenderQuestionUserSpoke() {
		t.Fatalf("runtime reply = %+v", answer)
	}
}

func TestSupervisorCodexQuestionFollowsTheNodeCardLifecycle(t *testing.T) {
	for _, event := range []string{"owner chat", "supervisor removal"} {
		t.Run(event, func(t *testing.T) {
			ft, node := newCardFleet(t, true)
			supervisorQuestionTodo(t, ft, sourceLeader, false)
			ix := testNativeQuestion(t, "mac", supervisorQuestionAgent, "", askUserArgs)
			ix.Agent, ix.ToolName = "codex", "request_user_input"
			listCodex(ft.s, ix)
			card, ok := ft.s.pendingIx(ix.ID)
			if !ok || !card.SupervisorPending || len(ft.s.heldAsks(onlyTodo(ft.s).ID, supervisorQuestionMain)) != 1 {
				t.Fatalf("native question did not stay with Main: %+v", card)
			}
			if event == "owner chat" {
				ft.s.UserSpoke(t.Context(), SessionRef{MachineID: ix.MachineID, SessionID: ix.SessionID})
			} else {
				ft.s.supervisorGone(t.Context(), leaderRef(ix.MachineID, ix.SessionID), true)
			}
			if _, ok := ft.s.pendingIx(ix.ID); ok {
				t.Fatal("question still pending after dismissal")
			}
			node.mu.Lock()
			defer node.mu.Unlock()
			if len(node.answers) != 1 || node.answers[0]["id"] != ix.ID {
				t.Fatalf("node resolutions = %+v", node.answers)
			}
			r, ok := node.answers[0]["resolution"].(map[string]any)
			if !ok || r["dismiss"] != true || event == "owner chat" && r["reason"] != proto.DismissedInChat {
				t.Fatalf("node resolution = %+v", r)
			}
		})
	}
}

func TestSupervisorGoneCancelsTheQuestionAndReleasesItsRuntime(t *testing.T) {
	ft := newFleetTest(t)
	todo := supervisorQuestionTodo(t, ft, sourceLeader, false)
	ix := testNativeQuestion(t, "mac", supervisorQuestionAgent, "", askUserArgs)
	ref := leaderRef(ix.MachineID, ix.SessionID)
	if _, _, err := ft.s.updateSupervision(t.Context(), todo.ID, func(v *Supervision) bool {
		v.Supervisor, v.SupervisorSource, v.Above = ref, "auto", supervisorQuestionMain
		return true
	}); err != nil {
		t.Fatal(err)
	}
	done := startSupervisorQuestion(t, ft, ix)
	if !ft.s.supervisorGone(t.Context(), ref, true) {
		t.Fatal("the removed supervisor's to-do did not move back")
	}
	if answer := nativeQuestionResult(t, done); !answer.Dismiss {
		t.Fatalf("runtime reply = %+v", answer)
	}
	if _, ok := ft.s.pendingIx(ix.ID); ok {
		t.Fatal("the removed supervisor's question is still pending")
	}
	if status, _, _ := ft.s.outcome(ix.ID); status != "cancelled" {
		t.Fatalf("question history = %q", status)
	}
}

func TestSupervisorAnswersWorkerChoicesAndEscalatesReservedCards(t *testing.T) {
	for _, kind := range []string{proto.IxQuestion, "free-text", proto.IxPermission, proto.IxPlan, proto.IxScreen, "irreversible"} {
		t.Run(kind, func(t *testing.T) {
			ft := newFleetTest(t)
			s := ft.s
			setSettings(t, s, func(v *Settings) { v.Main, v.MachineID = supervisorQuestionMain, "mac" })
			td := Todo{ID: "managed", Origin: supervisorQuestionMain, Supervision: &Supervision{Supervisor: leaderRef("mac", supervisorQuestionAgent), Above: supervisorQuestionMain},
				Agents: []TodoAgent{{MachineID: "mac", SessionID: supervisorQuestionAgent, Source: sourceLeader}, {MachineID: "mac", SessionID: supervisorQuestionWorker, Source: sourceWorker}}}
			putTodo(s, td)
			rows := []proto.Session{{SessionID: supervisorQuestionMain, Assistant: true, Status: proto.StatusIdle}, {SessionID: supervisorQuestionAgent, Status: proto.StatusIdle}, {SessionID: supervisorQuestionWorker, Agent: "codex", Status: proto.StatusBlocked, State: proto.StateNeedsYou}}
			ft.d.setSessions("mac", rows)
			ft.f.setSessions("mac", rows...)
			ix := testNativeQuestion(t, "mac", supervisorQuestionWorker, "", askUserArgs)
			ix.Agent, ix.ToolName = "codex", "request_user_input"
			ix.Questions = []proto.Question{{Question: "Which format?", Options: []proto.QuestionOption{{Label: "CSV, UTF-8"}, {Label: "JSON"}}}}
			switch kind {
			case proto.IxQuestion:
			case "free-text":
				ix.Questions[0].Options = nil
			case "irreversible":
				ix.Reversible = new(false)
			default:
				ix.Kind, ix.Questions = kind, nil
				if kind == proto.IxScreen {
					ix.Dialog = &dialogwire.Dialog{Question: "Choose a profile?", Options: []dialogwire.Option{{Label: "Local"}, {Label: "Remote"}}}
				}
			}
			var done <-chan proto.Resolution
			if kind == proto.IxQuestion || kind == "free-text" {
				done = startSupervisorQuestion(t, ft, ix)
				if card, ok := s.pendingIx(ix.ID); !ok || !card.SupervisorPending || !card.Delegating {
					t.Fatal("native card did not reach the worker's supervisor")
				}
			} else {
				reply := make(chan proto.Resolution, 1)
				done = reply
				s.fleet.mu.Lock()
				s.ixMapLocked()[ix.ID] = &pending{ix: ix, done: reply, agentAsks: true}
				s.fleet.mu.Unlock()
				if !s.routeAsk(t.Context(), ix) {
					t.Fatal("managed card did not reach the supervisor")
				}
			}
			call := func(name string, args map[string]any) proto.ToolResult {
				return s.mcpCall(t.Context(), "mac", supervisorQuestionAgent, name, mustMarshalJSON(t, args), false)
			}
			result := call("interaction_answer", map[string]any{"interaction_id": ix.ID, "session_id": ix.SessionID, "answers": map[string]string{"Which format?": "CSV, UTF-8"}})
			if kind == proto.IxQuestion || kind == "free-text" || kind == "irreversible" {
				if result.IsError {
					t.Fatal(resultText(result))
				}
				if res := nativeQuestionResult(t, done); res.AnsweredBy != proto.AnsweredByAssistant || res.Answers["Which format?"] != "CSV, UTF-8" {
					t.Fatalf("wrong reply: %+v", res)
				}
				return
			}
			if !result.IsError || len(done) != 0 {
				t.Fatalf("reserved answer: %s", resultText(result))
			}
			if res := call("ask_escalate", map[string]any{"todo_id": td.ID, "reason": "Owner approval required", "recommend": "Review the scope"}); res.IsError {
				t.Fatal(resultText(res))
			}
			if len(s.heldAsks(td.ID, supervisorQuestionMain)) != 0 || len(s.heldAsks(td.ID, td.Supervision.Supervisor)) != 1 || len(done) != 0 {
				t.Fatal("escalation moved or answered a pending card")
			}
			choice := "Deny"
			if kind == proto.IxScreen {
				choice = "Local"
			}
			if res := call("interaction_answer", map[string]any{"session_id": ix.SessionID, "interaction_id": ix.ID, "answers": map[string]string{"1": choice}}); res.IsError {
				t.Fatal(resultText(res))
			}
			if res := nativeQuestionResult(t, done); res.AnsweredBy != proto.AnsweredByAssistant {
				t.Fatalf("settlement: %+v", res)
			}
		})
	}
}
