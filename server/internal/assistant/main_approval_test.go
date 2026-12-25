package assistant

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// quietWorkerPrompt is a permission request as Claude Code raises it in the worker of a quiet task that a Supervisor
// Agent watches, from a node that leaves its summary out.
func quietWorkerPrompt(t *testing.T) (*fleetTest, proto.Interaction) {
	t.Helper()
	ft := newFleetTest(t)
	todo := supervisorQuestionTodo(t, ft, sourceLeader, false)
	if row, ok := ft.s.decoratedSession("mac", supervisorQuestionWorker); !todo.Quiet || !ok || !row.Quiet {
		t.Fatalf("the worker's task is not quiet: %+v", row)
	}
	now := time.Now().UTC()
	return ft, proto.Interaction{ID: supervisorQuestionWorker + "-req-1", MachineID: "mac", SessionID: supervisorQuestionWorker, Cwd: "/code/app",
		Kind: proto.IxPermission, ToolName: "Bash", ToolUseID: "tool-1", ToolInput: json.RawMessage(`{"command":"make test"}`),
		Resumable: true, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
}

// answerAs calls interaction_answer as conversation self does.
func answerAs(t *testing.T, ft *fleetTest, self string, ix proto.Interaction, answer, reason string) (string, bool) {
	t.Helper()
	r := ft.s.Tool(t.Context(), ToolCall{Name: "interaction_answer", Arguments: approvalArgs(t, ix, answer, reason), MachineID: "mac", SessionID: self})
	return resultText(r), !r.IsError
}

func approvalArgs(t *testing.T, ix proto.Interaction, answer, reason string) json.RawMessage {
	t.Helper()
	return mustMarshalJSON(t, map[string]any{"interaction_id": ix.ID, "session_id": ix.SessionID,
		"answers": map[string]string{"1": answer}, "reason": reason})
}

// The owner sees a worker's approval wherever they look, also when a Supervisor Agent watches it on a quiet task: it was
// held for a conversation that could not answer it, and a quiet row is left out of every "Needs you".
func TestAnApprovalOfAQuietSupervisedWorkerReachesTheOwner(t *testing.T) {
	ft, ix := quietWorkerPrompt(t)
	done := startSupervisorQuestion(t, ft, ix)
	var told assistantwire.FleetInteraction
	if err := json.Unmarshal(ft.toldOf(assistantwire.EventFleetInteraction)[0], &told); err != nil {
		t.Fatal(err)
	}
	if told.Interaction.ID != ix.ID || told.Interaction.SupervisorPending || told.Interaction.Delegating {
		t.Fatalf("the apps got a card they do not draw: %+v", told.Interaction)
	}
	if got := ft.pushesOf(assistantwire.NotifyInput, 1, 5*time.Second); len(got) != 1 || got[0].Interaction.ID != ix.ID {
		t.Fatalf("the owner was not told: %+v", got)
	}
	row, _ := ft.s.decoratedSession("mac", ix.SessionID)
	if row.Quiet || row.State != proto.StateNeedsYou {
		t.Fatalf("the row keeps the card out of Needs you: quiet=%v state=%s", row.Quiet, row.State)
	}
	yes := true
	if err := ft.s.resolve(ix.ID, proto.Resolution{Allow: &yes}); err != nil {
		t.Fatal(err)
	}
	if r := <-done; r.Allow == nil || !*r.Allow || r.AnsweredBy != "" {
		t.Fatalf("the owner's answer = %+v", r)
	}
	ft.waitPending(0)
	if row, _ := ft.s.decoratedSession("mac", ix.SessionID); !row.Quiet {
		t.Fatal("the quiet task stays loud after its approval was answered")
	}
}

// A question of the same worker goes to the conversation above it, so its row stays quiet.
func TestAQuietWorkersQuestionStaysQuiet(t *testing.T) {
	ft, ix := quietWorkerPrompt(t)
	question := testNativeQuestion(t, "mac", ix.SessionID, "", askUserArgs)
	ft.s.fleet.mu.Lock()
	ft.s.ixMapLocked()[question.ID] = &pending{ix: question, told: true}
	ft.s.fleet.mu.Unlock()
	if row, _ := ft.s.decoratedSession("mac", ix.SessionID); !row.Quiet {
		t.Fatal("a question made the quiet task loud")
	}
}

// The main conversation allows or denies a worker's request for the owner, and the call the agent is blocked on returns.
func TestMainAnswersAnAgentsPermissionRequest(t *testing.T) {
	for _, tc := range []struct {
		answer        string
		allow, always bool
	}{{"Allow", true, false}, {"Always allow", true, true}, {"Deny", false, false}} {
		t.Run(tc.answer, func(t *testing.T) {
			ft, ix := quietWorkerPrompt(t)
			done := startSupervisorQuestion(t, ft, ix)
			out, ok := answerAs(t, ft, supervisorQuestionMain, ix, tc.answer, "The owner asked for this run")
			if !ok || !strings.Contains(out, "permission needed for Bash → "+tc.answer) {
				t.Fatalf("answer: %v %s", ok, out)
			}
			var r proto.Resolution
			select {
			case r = <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("the agent is still blocked")
			}
			if r.Allow == nil || *r.Allow != tc.allow || r.Always != tc.always || r.Dismiss || r.AnsweredBy != proto.AnsweredByAssistant ||
				r.Reason != "The owner asked for this run" || (r.Message != "") == tc.allow {
				t.Fatalf("resolution = %+v", r)
			}
			ft.waitPending(0)
			if status, kept, _ := ft.st.InteractionOutcome(t.Context(), ix.ID); status != "resolved" || kept == nil || kept.AnsweredBy != proto.AnsweredByAssistant {
				t.Fatalf("history: %q %+v", status, kept)
			}
			if out, ok := answerAs(t, ft, supervisorQuestionMain, ix, "Deny", ""); ok {
				t.Fatalf("answered twice: %s", out)
			}
		})
	}
}

// Main answers for a Supervisor Agent too: nobody else could.
func TestMainAnswersASupervisorAgentsPermissionRequest(t *testing.T) {
	ft, ix := quietWorkerPrompt(t)
	ix.ID, ix.SessionID = supervisorQuestionAgent+"-req-1", supervisorQuestionAgent
	done := startSupervisorQuestion(t, ft, ix)
	if out, ok := answerAs(t, ft, supervisorQuestionMain, ix, "Allow", ""); !ok {
		t.Fatal(out)
	}
	if r := <-done; !r.Allowed() {
		t.Fatalf("resolution = %+v", r)
	}
}

// No other conversation may, nor an Agent that calls the tool past its own list of tools.
func TestOnlyMainAnswersAPermissionRequest(t *testing.T) {
	ft, ix := quietWorkerPrompt(t)
	machine, _ := ft.s.fleetMachine("mac")
	other := proto.Session{SessionID: "other-conversation", Cwd: machine.assistantCwd(), Status: proto.StatusIdle}
	rows := append(ft.s.nodeSessions("mac"), other)
	ft.sessions("mac", rows...)
	ft.f.setSessions("mac", rows...)
	done := startSupervisorQuestion(t, ft, ix)
	for self, refusal := range map[string]string{
		other.SessionID:          "only the user can answer it in the app",
		supervisorQuestionWorker: "only the owner", // its own request
	} {
		if out, ok := answerAs(t, ft, self, ix, "Allow", ""); ok || !strings.Contains(out, refusal) {
			t.Fatalf("%s: approved %v: %s", self, ok, out)
		}
	}
	if r := ft.s.mcpCall(t.Context(), "mac", supervisorQuestionWorker, "interaction_answer", approvalArgs(t, ix, "Allow", ""), false); !r.IsError {
		t.Fatalf("a worker has the tool: %s", resultText(r))
	}
	if card, ok := ft.s.pendingIx(ix.ID); !ok || card.SupervisorPending || len(done) != 0 {
		t.Fatalf("a refused answer changed the card: %v %+v", ok, card)
	}
	if err := ft.s.resolve(ix.ID, proto.Resolution{Dismiss: true}); err != nil {
		t.Fatal(err)
	}
	<-done
}

// A Supervisor Agent answers its own worker's question with the tool, never its permission request.
func TestASupervisorAgentCannotApproveItsWorkersRequest(t *testing.T) {
	s, f, id := leaderDecisionFixture(t)
	worker, _ := workerAgent(todoNow(s, id))
	question := askOn("ix_question", "What cadence?", false, "Hourly", "Daily")
	question.MachineID, question.SessionID = worker.MachineID, worker.SessionID
	permission := question
	permission.ID, permission.Kind, permission.ToolName, permission.Questions = "ix_permission", proto.IxPermission, "Bash", nil
	q := f.withQueue(question, permission)
	call := func(ix proto.Interaction, answer string) proto.ToolResult {
		return s.mcpCall(t.Context(), "box", "s1", "interaction_answer", approvalArgs(t, ix, answer, ""), false)
	}
	for _, answer := range []string{"Allow", "Always allow", "Deny"} {
		if r := call(permission, answer); !r.IsError || !strings.Contains(resultText(r), "only the user can answer it in the app") {
			t.Fatalf("%s: %s", answer, resultText(r))
		}
	}
	if r := call(question, "Hourly"); r.IsError {
		t.Fatalf("the supervisor does not reach its worker at all: %s", resultText(r))
	}
	if _, waits := q.pending[permission.ID]; !waits || len(q.answered) != 1 {
		t.Fatalf("answered: %v", q.answered)
	}
}

// What stays the owner's even for Main.
func TestMainLeavesTheOwnersOwnConfirmationsAlone(t *testing.T) {
	for name, edit := range map[string]func(*proto.Interaction, *pending){
		"Main's own request":        func(ix *proto.Interaction, _ *pending) { ix.SessionID = supervisorQuestionMain },
		"a hook rule for the owner": func(ix *proto.Interaction, _ *pending) { ix.HookRoute = "ask_owner" },
		"a password":                func(ix *proto.Interaction, _ *pending) { ix.Fields = []proto.Field{{Key: "password", Secret: true}} },
		"a secret":                  func(ix *proto.Interaction, _ *pending) { ix.Secret = true },
		"a secret hand-off":         func(ix *proto.Interaction, _ *pending) { ix.ToolName = proto.SecretHandoffTool },
		"Persona's own card":        func(_ *proto.Interaction, p *pending) { p.agentAsks = false },
		"a plan":                    func(ix *proto.Interaction, _ *pending) { ix.Kind = proto.IxPlan },
		"a terminal dialog":         func(ix *proto.Interaction, _ *pending) { ix.Kind = proto.IxScreen },
	} {
		t.Run(name, func(t *testing.T) {
			ft, ix := quietWorkerPrompt(t)
			p := &pending{done: make(chan proto.Resolution, 1), agentAsks: true, told: true}
			edit(&ix, p)
			p.ix = ix
			// The fixture's first session list is still being worked on in the background, and that work syncs the
			// cards again: wait it out, so none of it reads a list older than the one below.
			fleetSettled(ft.s)
			waitFor(t, "the conversation origins backfill", func() bool {
				ft.s.origins.mu.Lock()
				defer ft.s.origins.mu.Unlock()
				return !ft.s.origins.running
			})
			ft.s.fleet.mu.Lock()
			ft.s.ixMapLocked()[ix.ID] = p
			ft.s.fleet.mu.Unlock()
			// A terminal dialog's card lasts only while its session is blocked on it: a sync of an idle one ends it.
			if ix.Kind == proto.IxScreen {
				rows := ft.s.nodeSessions("mac")
				for i := range rows {
					if rows[i].SessionID == ix.SessionID {
						rows[i].Status = proto.StatusBlocked
					}
				}
				ft.sessions("mac", rows...)
				ft.f.setSessions("mac", rows...)
			}
			if out, ok := answerAs(t, ft, supervisorQuestionMain, ix, "Allow", ""); ok || !strings.Contains(out, "only the") {
				t.Fatalf("answered: %v %s", ok, out)
			}
			if _, ok := ft.s.pendingIx(ix.ID); !ok || len(p.done) != 0 {
				t.Fatal("a refused answer resolved the card")
			}
		})
	}
}
