package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/sessionlist"
)

// answerArchiveCard answers the next card on the phone (allow or decline) and returns it; fails when none comes.
func answerArchiveCard(t *testing.T, s *Service, allow bool, shown chan<- proto.Interaction) {
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if qs := s.pendingQuestions(); len(qs) == 1 {
			raw, _ := json.Marshal(proto.Resolution{Allow: &allow})
			if _, err := s.Action(context.Background(), Action{Op: "answer", InteractionID: qs[0].ID, Answer: raw}); err != nil {
				t.Error(err)
			}
			shown <- qs[0]
			return
		}
	}
	t.Error("no card on the phone")
	close(shown)
}

func archiveTool(t *testing.T, ft *fleetTest, name string, args map[string]any) (string, error) {
	t.Helper()
	return runJSON(t, ft.s, "conv1", name, args)
}

// agent_archive, and with restore its way back: the apps' reversible archive, without a card; agents_list leaves archived ones out
// unless asked for them; already archived / not archived change nothing; unknown sessions and Persona's own
// conversations are refused.
func TestAgentArchiveTool(t *testing.T) {
	ft, row := closeTestService(t, nil)
	args := map[string]any{"session_id": row.SessionID}
	res, err := archiveTool(t, ft, "agent_archive", args)
	if err != nil || !strings.Contains(res, "Archived") || !strings.Contains(res, "still open on the computer") {
		t.Fatalf("archive: %s %v", res, err)
	}
	if !archivedIDs(t, ft.s)[row.SessionID] || len(retiredOf(ft)) != 0 || len(ft.s.pendingQuestions()) != 0 {
		t.Fatal("archive: not archived, or closed, or asked")
	}
	if list := ft.s.describeAgents(context.Background(), "all", "", ""); !strings.Contains(list, row.SessionID+" ") ||
		!strings.Contains(list, "· archived") {
		t.Fatalf("all: %s", list)
	}
	if list := ft.s.describeAgents(context.Background(), "idle", "", ""); strings.Contains(list, row.SessionID) {
		t.Fatalf("idle lists an archived session: %s", list)
	}
	if list := ft.s.describeAgents(context.Background(), "archived", "", ""); !strings.Contains(list, row.SessionID) {
		t.Fatalf("archived: %s", list)
	}
	if res, err := archiveTool(t, ft, "agent_archive", args); err != nil || !strings.Contains(res, "archived already") {
		t.Fatalf("again: %s %v", res, err)
	}

	restore := map[string]any{"session_id": row.SessionID, "restore": true}
	res, err = archiveTool(t, ft, "agent_archive", restore)
	if err != nil || !strings.Contains(res, "Restored") {
		t.Fatalf("unarchive: %s %v", res, err)
	}
	if archivedIDs(t, ft.s)[row.SessionID] {
		t.Fatal("still archived")
	}
	if list := ft.s.describeAgents(context.Background(), "archived", "", ""); strings.Contains(list, row.SessionID) {
		t.Fatalf("archived lists a restored session: %s", list)
	}
	if res, err := archiveTool(t, ft, "agent_archive", restore); err != nil || !strings.Contains(res, "not archived") {
		t.Fatalf("unarchive again: %s %v", res, err)
	}

	if _, err := archiveTool(t, ft, "agent_archive", map[string]any{"session_id": "no-such-session"}); err == nil ||
		!strings.Contains(err.Error(), "no agent") {
		t.Fatalf("unknown session: %v", err)
	}
	machine, _ := ft.s.fleetMachine("mac")
	conv := proto.Session{SessionID: "persona-conv", Agent: "claude", Cwd: machine.assistantCwd(), Status: proto.StatusIdle,
		UpdatedAt: time.Now().Add(-time.Hour)}
	ft.d.setSessions("mac", []proto.Session{row, conv})
	if _, err := archiveTool(t, ft, "agent_archive", map[string]any{"session_id": conv.SessionID}); err == nil ||
		!strings.Contains(err.Error(), "not a coding agent") {
		t.Fatalf("assistant conversation: %v", err)
	}
	if archivedIDs(t, ft.s)[conv.SessionID] {
		t.Fatal("archived an assistant conversation")
	}
}

// A busy agent is not archived (nothing changes); one that finished and waits for the user's reply is.
func TestAgentArchiveToolRefusesBusy(t *testing.T) {
	ft, row := closeTestService(t, func(s *proto.Session) { s.Status, s.State = proto.StatusWorking, proto.StateWorking })
	_, err := archiveTool(t, ft, "agent_archive", map[string]any{"session_id": row.SessionID})
	if err == nil || !strings.Contains(err.Error(), "refused") || !strings.Contains(err.Error(), "Nothing changed") {
		t.Fatalf("busy: %v", err)
	}
	if len(archivedIDs(t, ft.s)) != 0 {
		t.Fatal("a busy agent was archived")
	}
	ft, row = closeTestService(t, nil)
	ft.s.fleetTakeSnapshot(Snapshot{Work: workReport(true, map[string]proto.WorkState{
		row.SessionID: {Phase: proto.WorkBlocked, On: proto.WaitUser, Line: "Merge it?", TurnAt: row.UpdatedAt}})})
	if res, err := archiveTool(t, ft, "agent_archive", map[string]any{"session_id": row.SessionID}); err != nil ||
		!strings.Contains(res, "Archived") {
		t.Fatalf("awaiting reply: %s %v", res, err)
	}
}

// agent_archive with close archives and closes an idle agent directly without a tool approval card.
func TestAgentArchiveCloseToolConfirms(t *testing.T) {
	ft, row := closeTestService(t, nil)
	args := map[string]any{"session_id": row.SessionID, "close": true}
	res, err := archiveTool(t, ft, "agent_archive", args)
	if err != nil || !strings.Contains(res, "close: closed") {
		t.Fatalf("close: %s %v", res, err)
	}
	if len(ft.s.pendingQuestions()) != 0 {
		t.Fatal("archive and close showed a confirmation card")
	}
	if got := retiredOf(ft); len(got) != 1 || got[0] != row.SessionID || !archivedIDs(t, ft.s)[row.SessionID] {
		t.Fatalf("retired %v, archived %v", got, archivedIDs(t, ft.s))
	}
}

func TestAgentArchiveCloseDoesNotReportSessionGone(t *testing.T) {
	for _, accepted := range []bool{false, true} {
		t.Run(fmt.Sprint(accepted), func(t *testing.T) {
			ctx := t.Context()
			ft, row := closeTestService(t, nil)
			s := ft.s
			todo, err := s.createTodo(ctx, "Example review", "Collect the result.", "conv1", "")
			if err != nil {
				t.Fatal(err)
			}
			if err := s.superviseTodo(ctx, todo.ID, "conv1", []string{"Checks pass"}, 30); err != nil {
				t.Fatal(err)
			}
			if err := s.linkTodoAgent(ctx, todo.ID, row.MachineID, row.SessionID, row.Title, row.Cwd, row.Agent); err != nil {
				t.Fatal(err)
			}
			linkedLongAgo(s, todo.ID)
			ft.f.setSessions("mac", row)
			ft.f.mu.Lock()
			ft.f.devices = []Device{{ID: "mac", Online: true, Reachable: true}}
			ft.f.mu.Unlock()
			if accepted {
				if closed, err := s.closeTodo(ctx, todo.ID, reviewClose(true, "Checks passed"), nil); err != nil || !closed {
					t.Fatalf("accept: %v, %v", closed, err)
				}
			}
			ft.f.answerNode(deviceSessionRetire, func(_ string, _ json.RawMessage) (any, error) {
				if !s.archiveCloseRequested(row.MachineID, row.SessionID) {
					t.Error("the archive close intent was not saved before retire")
				}
				ft.d.setSessions("mac", nil)
				ft.f.sessions["mac"] = nil // the fake holds its lock while answering the node call
				return map[string]any{"closed": true}, nil
			})
			if accepted {
				out, err := archiveTool(t, ft, "agent_archive", map[string]any{"session_id": row.SessionID, "close": true})
				if err != nil || !strings.Contains(out, "close: closed") {
					t.Fatalf("agent_archive = %q, %v", out, err)
				}
				if agent := todoNow(s, todo.ID).Agents[0]; agent.ReleasedAt == nil {
					t.Fatal("the accepted to-do still has an active link")
				}
			} else {
				out, err := s.archiveAndCloseAgentSession(ctx, row.MachineID, row.SessionID)
				if err != nil || !out.Closed {
					t.Fatalf("archive and close = %+v, %v", out, err)
				}
				s.orphanWatch(ctx, time.Now())
				if g, ok := s.orphanSignal(todoNow(s, todo.ID)); ok {
					t.Fatalf("intentional close produced a fault: %+v", g)
				}
				if _, err := s.setAgentArchive(ctx, row.MachineID, row.SessionID, false); err != nil {
					t.Fatal(err)
				}
				s.orphanWatch(ctx, time.Now())
				if g, ok := s.orphanSignal(todoNow(s, todo.ID)); !ok || g.FaultKind != "session_gone" {
					t.Fatalf("an unmarked disappearance no longer faults: %+v, %v", g, ok)
				}
			}
		})
	}
}

// A busy agent is refused; one that runs a /loop can still be archived without close.
func TestAgentArchiveCloseToolRefusesBusy(t *testing.T) {
	ft, row := closeTestService(t, func(s *proto.Session) { s.Loop = &proto.LoopInfo{} })
	args := map[string]any{"session_id": row.SessionID, "close": true}
	_, err := archiveTool(t, ft, "agent_archive", args)
	if err == nil || !strings.Contains(err.Error(), "refused") || !strings.Contains(err.Error(), "without close") {
		t.Fatalf("busy: %v", err)
	}
	if len(ft.s.pendingQuestions()) != 0 || len(retiredOf(ft)) != 0 || len(archivedIDs(t, ft.s)) != 0 {
		t.Fatal("a refused archive and close asked or changed something")
	}
	delete(args, "close")
	if res, err := archiveTool(t, ft, "agent_archive", args); err != nil || !strings.Contains(res, "Archived") {
		t.Fatalf("archive only: %s %v", res, err)
	}
}

// When the close does not happen the session stays archived, and the answer says it is still open and why.
func TestAgentArchiveCloseToolReportsPartialFailure(t *testing.T) {
	ft, row := closeTestService(t, nil)
	ft.f.mu.Lock()
	ft.f.retireErr = &rpc.Error{Code: "not_retirable", Message: "this session belongs to another tool"}
	ft.f.mu.Unlock()
	res, err := archiveTool(t, ft, "agent_archive", map[string]any{"session_id": row.SessionID, "close": true})
	if err != nil || !strings.Contains(res, "still open on the computer (close: refused)") ||
		!strings.Contains(res, "this session belongs to another tool") || !strings.Contains(res, "agent_archive restore") {
		t.Fatalf("refused close: %s %v", res, err)
	}
	if !archivedIDs(t, ft.s)[row.SessionID] || len(retiredOf(ft)) != 0 || len(ft.s.pendingQuestions()) != 0 {
		t.Fatal("a refused close undid the archive, closed it, or asked")
	}
}

func TestOnlyOwnerCanExplicitlyRestoreADeletedAgent(t *testing.T) {
	ft, row := closeTestService(t, nil)
	ft.f.mu.Lock()
	ft.f.hello.SessionDeletions = sessionlist.ByMachine{"mac": {row.SessionID: time.Now().UTC()}}
	ft.f.mu.Unlock()
	if _, err := archiveTool(t, ft, "agent_archive", map[string]any{"session_id": row.SessionID, "restore": true}); err == nil {
		t.Fatal("agent_archive restored an Agent removed by the owner")
	}
	r := httptest.NewRequest(http.MethodPost, "/unarchive", nil)
	r.SetPathValue("sid", row.SessionID)
	w := httptest.NewRecorder()
	ft.s.setAgentSessionArchive(w, r, "mac", false)
	if w.Code != http.StatusOK || ft.s.sessionDeleted(t.Context(), "mac", row.SessionID) {
		t.Fatalf("explicit owner restore %d: %s", w.Code, w.Body.String())
	}
	restored, ok := ft.s.agentSession(t.Context(), "mac", row.SessionID)
	if !ok || restored.Archived || !restored.ExplicitArchiveRestore() {
		t.Fatalf("owner restore did not publish the explicit generation: %+v", restored)
	}

	if _, err := archiveTool(t, ft, "agent_archive", map[string]any{"session_id": row.SessionID}); err != nil {
		t.Fatal(err)
	}
	archived, ok := ft.s.agentSession(t.Context(), "mac", row.SessionID)
	if !ok || !archived.Archived || ft.s.sessionDeleted(t.Context(), "mac", row.SessionID) {
		t.Fatalf("a later archive discarded the owner's restore: %+v", archived)
	}
}
