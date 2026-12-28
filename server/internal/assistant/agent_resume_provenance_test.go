package assistant

import (
	"context"
	"encoding/json"
	"maps"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func codexHistorySession(sid string, cause proto.StopCause, status string) proto.Session {
	return proto.Session{
		SessionID: sid, MachineID: "box", Agent: "codex", SourceKind: "codex_history",
		Status:         status,
		Capabilities:   &proto.SessionCapabilities{Read: true, Terminal: true, StopCause: cause},
		ReadOnlyReason: "stopped",
	}
}

func TestAssistantResumeProvenanceMatrix(t *testing.T) {
	causes := []proto.StopCause{proto.StopIdle, proto.StopTaskCompleted, proto.StopRestart, proto.StopUsageLimit, proto.StopTransientError}
	for _, source := range []string{"ordinary", "codex_history"} {
		statuses := []string{proto.StatusOffline, proto.StatusInterrupted}
		if source == "codex_history" {
			statuses = append(statuses, proto.StatusDone)
		}
		for _, cause := range causes {
			for _, status := range statuses {
				name := source + "/" + cause.String() + "/" + string(status)
				t.Run(name, func(t *testing.T) {
					s, f := newQuietService(t)
					c := stoppedBoxAgent("resume01")
					c.Capabilities.StopCause, c.Status = cause, status
					if source == "codex_history" {
						c = codexHistorySession("resume01", cause, status)
					}
					f.setSessions("box", c)
					resumingNode(f)
					original := onBoxTask(t, s, c.SessionID, "conv1", false, "The original acceptance criteria")
					res, err := runResult(t, s, "conv1", "agent_send", map[string]any{
						"session_id": c.SessionID, "text": "Continue the same task",
					})
					if err != nil {
						t.Fatal(err)
					}
					want := map[string]any{"resume_session_id": c.SessionID, "prompt": "Continue the same task", "resume_automatic": true}
					if got := startCalls(f); len(got) != 1 || !maps.Equal(withoutAgentSendAnchor(t, res, got[0]), want) {
						t.Fatalf("session.start = %v, want exactly %v", got, want)
					}
					if sent := sentToAgent(f); len(sent) != 0 {
						t.Fatalf("session.send = %q", sent)
					}
					todo := onlyTodo(s)
					if todo.ID != original.ID || len(todo.Agents) != 1 || todo.Agents[0].SessionID != c.SessionID ||
						todo.Supervision == nil || todo.Supervision.Supervisor != "conv1" {
						t.Fatalf("resume changed the original supervised task: %+v", todo)
					}
				})
			}
		}
	}
}

// An Agent that the assistant may not bring back stays as it is when a task names it: a new one takes the task where it
// was stopped by the owner or for a reason nobody knows, and a view-only one is refused.
func TestAssistantResumeRejectsIneligibleProvenance(t *testing.T) {
	for _, tc := range []struct {
		name     string
		session  proto.Session
		replaced bool
	}{
		{"user stop", stoppedWith("userstop", proto.StopUser), true},
		{"unknown stop", stoppedWith("unknown1", proto.StopUnknown), true},
		{"future stop cause", stoppedWith("future01", proto.StopCause("future")), true},
		{"legacy node without capabilities", func() proto.Session {
			c := stoppedWith("legacy01", proto.StopUnknown)
			c.Capabilities = nil
			return c
		}(), true},
		{"external history source", func() proto.Session {
			c := codexHistorySession("external", proto.StopIdle, proto.StatusOffline)
			c.SourceKind = "external_history"
			return c
		}(), false},
		{"nonterminal codex history", func() proto.Session {
			c := codexHistorySession("noterm001", proto.StopIdle, proto.StatusOffline)
			c.Capabilities.Terminal = false
			return c
		}(), false},
		{"unreadable codex history", func() proto.Session {
			c := codexHistorySession("noread01", proto.StopIdle, proto.StatusOffline)
			c.Capabilities.Read = false
			return c
		}(), false},
		{"codex subagent", func() proto.Session {
			c := codexHistorySession("subagent1", proto.StopIdle, proto.StatusOffline)
			c.IsSubagent = true
			return c
		}(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f := newQuietService(t)
			f.setSessions("box", tc.session)
			f.answerNode(DeviceSessionStart, func(string, json.RawMessage) (any, error) {
				return map[string]any{"session": proto.Session{SessionID: "fresh001", Cwd: "/code", Agent: "claude"}}, nil
			})
			before := taskCount(s)
			_, err := giveTask(t, s, "conv1", tc.session.SessionID, "Continue", nil)
			if tc.replaced {
				starts := startCalls(f)
				if err != nil || len(starts) != 1 || starts[0]["resume_session_id"] != nil || len(sentToAgent(f)) != 0 {
					t.Fatalf("err %v, starts %v, sent %q", err, starts, sentToAgent(f))
				}
				if a, ok := workerAgent(mustTodo(t, s, "Follow up")); !ok || a.SessionID != "fresh001" || !a.Active() {
					t.Fatalf("who has the task: %+v", a)
				}
				return
			}
			if err == nil {
				t.Fatal("ineligible session resumed")
			}
			assertNoResumeSideEffects(t, f)
			if got := taskCount(s); got != before {
				t.Fatalf("task count changed from %d to %d", before, got)
			}
		})
	}
}

func TestCodexHistoryResumeCannotTakeAnotherConversationsTask(t *testing.T) {
	s, f := newQuietService(t)
	c := codexHistorySession("peerhist1", proto.StopIdle, proto.StatusInterrupted)
	f.setSessions("box", c)
	todo := onBoxTask(t, s, c.SessionID, "conv2", false, "Peer acceptance")
	_, err := runJSON(t, s, "conv1", "agent_send", map[string]any{
		"session_id": c.SessionID, "text": "Take over peer work",
	})
	if err == nil {
		t.Fatal("resumed a task owned by another conversation")
	}
	assertNoResumeSideEffects(t, f)
	if got := todoNow(s, todo.ID); got.Supervision == nil || got.Supervision.Supervisor != "conv2" || got.Agents[0].SessionID != c.SessionID {
		t.Fatalf("peer task changed: %+v", got)
	}
}

// Persona's own follow-ups never wake a stopped agent: only an agent_send resumes it.
func TestCodexHistoryAutomaticRelayStaysRefused(t *testing.T) {
	s, f := newQuietService(t)
	c := codexHistorySession("history01", proto.StopRestart, proto.StatusOffline)
	f.setSessions("box", c)
	todo := onBoxTask(t, s, c.SessionID, "conv1", false, "Keep the existing task")
	before := todoNow(s, todo.ID)
	if _, err := s.sendToTask(context.Background(), todo, "Automatic follow-up"); err == nil {
		t.Fatal("automatic relay reached eligible codex history")
	}
	assertNoResumeSideEffects(t, f)
	if got := todoNow(s, todo.ID); got.Title != before.Title || got.Notes != before.Notes || got.Supervision.Supervisor != before.Supervision.Supervisor ||
		len(got.Agents) != len(before.Agents) || got.Agents[0].SessionID != before.Agents[0].SessionID {
		t.Fatalf("task changed after a refused relay: before=%+v after=%+v", before, got)
	}
}

func assertNoResumeSideEffects(t *testing.T, f *fakeHub) {
	t.Helper()
	if starts := startCalls(f); len(starts) != 0 {
		t.Fatalf("session.start calls = %v", starts)
	}
	if sent := sentToAgent(f); len(sent) != 0 {
		t.Fatalf("session.send calls = %q", sent)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.starts) != 0 {
		t.Fatalf("replacement agent starts = %v", f.starts)
	}
}

func taskCount(s *Service) int {
	todoRead := s.todos.Read()
	defer todoRead.Close()
	return todoRead.Count()
}
