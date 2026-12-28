package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// stoppedBoxAgent is agent sid of box as a node after #4754 lists it once it stopped: read-only, its terminal kept.
func stoppedBoxAgent(sid string) proto.Session {
	c := boxAgent(sid)
	c.Status, c.State = proto.StatusOffline, ""
	c.Capabilities, c.ReadOnlyReason = &proto.SessionCapabilities{Read: true, Terminal: true, StopCause: proto.StopIdle}, "stopped"
	return c
}

// resumingNode has box's node answer session.start as a resume does: the same session, running again.
func resumingNode(f *fakeHub) {
	f.answerNode(DeviceSessionStart, func(_ string, params json.RawMessage) (any, error) {
		var p map[string]any
		_ = json.Unmarshal(params, &p)
		id, _ := p["resume_session_id"].(string)
		return map[string]any{"session": proto.Session{SessionID: id, Agent: "claude", Status: proto.StatusIdle}}, nil
	})
}

func TestAgentSendUncertainResume(t *testing.T) {
	for _, tc := range []struct {
		name       string
		full       bool
		failedCall string
	}{
		{"with first message", false, DeviceSessionStart},
		{"before first message", true, DeviceSessionStart},
		{"after compaction", true, DeviceSessionSend},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f := newQuietService(t)
			row := stoppedBoxAgent("sec00001")
			if tc.full {
				row.ContextTokens, row.ContextWindow = 190000, 200000
			}
			f.setSessions("box", row)
			resumingNode(f)
			f.answerNode(tc.failedCall, func(string, json.RawMessage) (any, error) { return nil, nodeAfterWrite })
			_, err := sendOnTask(t, s, row.SessionID, "Check the figures")
			want := "check with agent_read before sending again"
			if tc.full && tc.failedCall == DeviceSessionStart {
				want = "may have resumed without a first message"
			}
			if !errors.Is(err, nodeAfterWrite) || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "start a replacement") {
				t.Fatalf("resume returned %v; want %q", err, want)
			}
			if starts, sends := len(startCalls(f)), sessionSends(f); starts != 1 || (sends == 1) != (tc.failedCall == DeviceSessionSend) || sends > 1 {
				t.Fatalf("starts = %d, sends = %d", starts, sends)
			}
			if _, kept := s.openTodoOfAgent("box", row.SessionID); !kept {
				t.Fatal("lost supervision of the possibly resumed agent")
			}
		})
	}
}

// startCalls are the session.start params the nodes were asked for.
func startCalls(f *fakeHub) []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []map[string]any
	for _, c := range f.calls {
		if c.Method != DeviceSessionStart {
			continue
		}
		var p map[string]any
		_ = json.Unmarshal(c.Params, &p)
		out = append(out, p)
	}
	return out
}

// routedTexts are the routed lines on task todoID's card in conversation conv, in order.
func routedTexts(s *Service, conv, todoID string) []string {
	items, _, _ := s.feed(context.Background(), conv, time.Time{})
	var out []string
	for _, it := range items {
		if it.Kind != feedRouted || it.Ref != todoID {
			continue
		}
		var body map[string]string
		_ = json.Unmarshal(it.Body, &body)
		out = append(out, body["from"]+": "+body["text"])
	}
	return out
}

// agent_send to a stopped agent on the caller's own task resumes it through the user's Resume's node call (session.start
// with resume_session_id, prompt, and resume_automatic, so the node keeps its launcher, directory and permission mode),
// the text as its first message; nothing goes through session.send. The task's card says which agent was resumed and why.
func TestAssistantResumesAStoppedAgentOnATask(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", stoppedBoxAgent("stop0001"))
	resumingNode(f)
	res, err := sendOnTask(t, s, "stop0001", "根因清楚了，接着修")
	if err != nil {
		t.Fatal(err)
	}
	starts := startCalls(f)
	if len(starts) != 1 || !maps.Equal(withoutAgentSendAnchor(t, res, starts[0]), map[string]any{"resume_session_id": "stop0001", "prompt": "根因清楚了，接着修", "resume_automatic": true}) {
		t.Fatalf("session.start: %v", starts)
	}
	if sent := sentToAgent(f); len(sent) != 0 {
		t.Fatalf("session.send: %q", sent)
	}
	todo := onlyTodo(s)
	if todo.ID == "" || len(todo.Agents) != 1 || todo.Agents[0].SessionID != "stop0001" ||
		todo.Supervision == nil || todo.Supervision.Supervisor != "conv1" {
		t.Fatalf("task: %+v", todo)
	}
	if !strings.Contains(resultText(res), "Resumed stop0001 on box") || !strings.Contains(resultText(res), todo.ID) {
		t.Fatalf("receipt: %s", resultText(res))
	}
	routed := routedTexts(s, "conv1", todo.ID)
	if len(routed) != 2 || routed[0] != "assistant: 根因清楚了，接着修" || !strings.HasPrefix(routed[1], "assistant: ") ||
		!strings.Contains(routed[1], "stop0001") || !strings.Contains(routed[1], s.moreWorkReason(t.Context())) {
		t.Fatalf("routed: %q", routed)
	}
}

// A resume is refused before anything is asked, started or sent when it would leave the agent unsupervised (no task
// given and none of its own), would take another conversation's or the user's task, its computer is offline, or the
// agent's context is nearly full on a runtime Persona cannot compact (#11137: Claude Code and Codex are compacted
// instead); each refusal says why, and the last two suggest a new agent.
func TestAssistantResumeRefusals(t *testing.T) {
	full := stoppedBoxAgent("full0001")
	full.ContextTokens, full.ContextWindow, full.Agent = 190_000, 200_000, "pi"
	roomy := stoppedBoxAgent("roomy001")
	roomy.ContextTokens, roomy.ContextWindow = 100_000, 200_000
	for _, c := range []struct {
		name, sid string
		task      bool
		offline   bool
		want      []string
	}{
		{"unsupervised", "free0001", false, false, []string{"on no open task of yours", "Plan the work with task_plan"}},
		{"another conversation's task", "peer0001", false, false, []string{"of another conversation", "not yours to resume"}},
		{"the user's own todo", "user0001", false, false, []string{"user's own todo", "not yours to resume"}},
		{"offline", "free0001", true, true, []string{"could not resume free0001 on box", "task_plan without todo_id"}},
		{"context nearly full", "full0001", true, false, []string{"context is nearly full (190000 of 200000 tokens)", "pi has no compaction", "task_plan without todo_id"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, f := newQuietService(t)
			f.setSessions("box", stoppedBoxAgent("free0001"), stoppedBoxAgent("peer0001"), stoppedBoxAgent("user0001"), full, roomy)
			if c.offline {
				f.mu.Lock()
				f.down = map[string]bool{"box": true}
				f.mu.Unlock()
			}
			resumingNode(f)
			onBoxTask(t, s, "peer0001", "conv2", false, "peer criteria")
			onBoxTask(t, s, "user0001", "", false)
			if c.task {
				onBoxTask(t, s, c.sid, "conv1", false, "It is done")
			}
			_, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": c.sid, "text": "go on"})
			if err == nil {
				t.Fatal("resumed")
			}
			for _, want := range c.want {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("refusal lacks %q: %v", want, err)
				}
			}
			if len(startCalls(f)) != 0 || len(sentToAgent(f)) != 0 {
				t.Fatalf("started %v, sent %q", startCalls(f), sentToAgent(f))
			}
		})
	}
	// Half full is room enough.
	if contextFull(roomy) || !contextFull(full) || contextFull(stoppedBoxAgent("unknown1")) {
		t.Fatal("contextFull")
	}
}

// When the node cannot resume the agent (no session record, launcher unavailable, open elsewhere), the tool says why and
// suggests a new agent.
func TestAssistantResumeNodeRefusal(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", stoppedBoxAgent("stop0001"))
	f.answerNode(DeviceSessionStart, func(string, json.RawMessage) (any, error) {
		return nil, errors.New("launcher work-claude is not available on this computer")
	})
	_, err := sendOnTask(t, s, "stop0001", "go on")
	if err == nil || !strings.Contains(err.Error(), "could not resume stop0001 on box: launcher work-claude is not available") ||
		!strings.Contains(err.Error(), "task_plan without todo_id") {
		t.Fatalf("node refusal: %v", err)
	}
}
