package assistant

import (
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A supervisor Agent seated on a request asks about subtasks it does not sit on. Main answers with agent_send to the
// Agent: the question is settled on the subtask, which the supervisor then waits on and accepts.
func TestMainsAnswerToASeatedSupervisorSettlesItsSubtasksQuestion(t *testing.T) {
	for name, criteria := range map[string][]string{"a request with criteria": {"The release is out"}, "a request made by hand": nil} {
		t.Run(name, func(t *testing.T) {
			s, f, root, parts := seatRequest(t, todoTestDB(t), "page", "tests", "docs")
			if criteria != nil {
				s.superviseTodo(t.Context(), root.ID, "conv1", criteria, 0)
			}
			_, lead := attach(t, s, f, root.ID)
			billing, err := s.createTodo(t.Context(), "Billing export", "", "", "")
			if err != nil {
				t.Fatal(err)
			}
			export := planWithTool(t, s, f, part(billing.ID, "export", nil)).ID
			_, other := attach(t, s, f, billing.ID)
			page, tests, docs := parts[0].ID, parts[1].ID, parts[2].ID
			hideListedAgent(f, lead)
			f.mu.Lock()
			f.sessions[lead.MachineID] = append(f.sessions[lead.MachineID], proto.Session{SessionID: lead.SessionID, MachineID: lead.MachineID,
				Cwd: lead.Cwd, Agent: "claude", Status: proto.StatusIdle, UpdatedAt: time.Now()})
			f.mu.Unlock()

			ask := func(by TodoAgent, id, text string) {
				t.Helper()
				if res := leadCall(s, by, "report_to_supervisor", map[string]any{"kind": "question", "todo_id": id, "text": text}); res.IsError {
					t.Fatal(resultText(res))
				}
			}
			waits := func(want bool, ids ...string) {
				t.Helper()
				for _, id := range ids {
					cur := todoNow(s, id)
					e, _ := cur.OpenQuestion()
					phase := ""
					if cur.Supervision != nil {
						phase = cur.Supervision.ControlPhaseFor(cur)
					}
					if (e != nil) != want || (phase == supervision.WaitingHuman) != want {
						t.Fatalf("%s: open question %+v, control phase %q, want waiting %v", cur.Title, e, phase, want)
					}
				}
			}
			answer := func(text string) {
				t.Helper()
				if _, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": lead.SessionID, "text": text}); err != nil {
					t.Fatal(err)
				}
			}
			accept := func(id string) bool {
				workerReportedDone(t, s, id)
				res := leadCall(s, lead, "task_review", acceptEveryCriterion(todoNow(s, id)))
				return !res.IsError && todoNow(s, id).DoneAt != nil
			}

			ask(lead, page, "Which region?")
			ask(lead, tests, "Which runner?")
			ask(other, export, "Which format?")
			waits(true, page, tests, export)
			waits(false, docs)

			// A message that names a subtask answers that one alone.
			answer("For " + page + ": region A. token=sample")
			waits(false, page, docs)
			waits(true, tests, export)
			if log := itemLog(t, s, page).Log; len(log) != 1 || log[0].Says != "For "+page+": region A. token=[redacted]" {
				t.Fatalf("subtask replies = %+v", log)
			}
			until := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
			if res := leadCall(s, lead, "task_review", withTodo(page, waitTaskArgs("Wait for the region to be up", until, ""))); res.IsError {
				t.Fatalf("waiting on the answered subtask: %s", resultText(res))
			}
			if !accept(page) || accept(tests) {
				t.Fatal("the answered subtask is held, or the asked one was closed over its question")
			}

			// One that names none answers all this Agent asked, and nothing another Agent asked.
			sent, err := s.supervisoryAction(withAgentSend(t.Context(), "Use the shared runner."), "server", "conv1", lead.MachineID, lead.SessionID)
			if err != nil {
				t.Fatal(err)
			}
			answer("Use the shared runner.")
			waits(false, tests)
			waits(true, export)
			if !accept(tests) {
				t.Fatal("the answered subtask is held")
			}

			// A delivery begun before a question was asked does not answer it.
			ask(lead, docs, "Publish the draft?")
			s.supervisedWriteDelivered(sent, lead.MachineID, DeviceSessionSend, sendParams(lead.SessionID, "Use the shared runner.", false))
			waits(true, docs, export)

			if res := leadCall(s, lead, "report_to_supervisor", map[string]any{"kind": "blocked", "todo_id": root.ID, "text": "Waiting for release clearance."}); res.IsError {
				t.Fatal(resultText(res))
			}

			// A review uses the same delivery path, but does not answer either question.
			review, err := s.supervisoryAction(t.Context(), "server", "conv1", lead.MachineID, lead.SessionID)
			if err != nil {
				t.Fatal(err)
			}
			s.supervisedWriteDelivered(review, lead.MachineID, DeviceSessionSend, sendParams(lead.SessionID, "Rework the draft.", false))
			waits(true, root.ID, docs, export)

			// A message resuming the Agent can answer just the named part, leaving the goal's block open.
			text := "For " + docs + ": publish it."
			resumed, err := s.supervisoryAction(withAgentSend(t.Context(), text), "server", "conv1", lead.MachineID, lead.SessionID)
			if err != nil {
				t.Fatal(err)
			}
			s.supervisedWriteDelivered(resumed, lead.MachineID, DeviceSessionStart, map[string]any{"resume_session_id": lead.SessionID, "prompt": text})
			waits(false, docs)
			waits(true, root.ID, export)
			answer("On " + root.ID + ": yes.")
			waits(false, root.ID)
			waits(true, export)
			if log := itemLog(t, s, root.ID).Log; len(log) != 1 || log[0].Says != "On "+root.ID+": yes." {
				t.Fatalf("goal replies = %+v", log)
			}
		})
	}
}

// What the owner writes into a seated supervisor's session answers what it asked about its subtasks, too.
func TestTheOwnersWordsToASeatedSupervisorSettleItsSubtasksQuestion(t *testing.T) {
	s, f, root, parts := seatRequest(t, todoTestDB(t), "page", "tests")
	_, lead := attach(t, s, f, root.ID)
	if res := leadCall(s, lead, "report_to_supervisor", map[string]any{"kind": "blocked", "todo_id": parts[0].ID, "text": "The key is missing."}); res.IsError {
		t.Fatal(resultText(res))
	}
	s.recordDirectOwnerInput(assistantwire.UserSpokeParams{MachineID: lead.MachineID, SessionID: lead.SessionID, Text: "I added the key"})
	cur := todoNow(s, parts[0].ID)
	if e, _ := cur.OpenQuestion(); e != nil {
		t.Fatalf("the owner's words left the question open: %+v", e)
	}
}
