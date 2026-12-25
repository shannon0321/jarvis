package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// speedTier11141 adds speed through JSON, as the settings and MCP callers do. Keeping the construction on the wire
// shape lets the acceptance test compile on a hub whose ModelTier does not have the field yet.
func speedTier11141(t *testing.T, tier ModelTier, speed string) ModelTier {
	t.Helper()
	raw, err := json.Marshal(tier)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if speed != "" {
		fields["speed"] = speed
	}
	raw, err = json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &tier); err != nil {
		t.Fatal(err)
	}
	return tier
}

func speedTask11141(t *testing.T, task PlanTask, speed string) PlanTask {
	t.Helper()
	raw, err := json.Marshal(task)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if speed != "" {
		fields["speed"] = speed
	}
	raw, err = json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &task); err != nil {
		t.Fatal(err)
	}
	return task
}

func speedField11141(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	speed, _ := fields["speed"].(string)
	return speed
}

type speedToolOutcome11141 struct {
	result             proto.ToolResult
	card               *proto.Interaction
	startsBeforeAnswer int
}

// runSpeedTool11141 answers a card if the call makes one, but also returns a call refused before a card. It never
// leaves a watcher behind waiting for a card that a correct refusal did not create.
func runSpeedTool11141(t *testing.T, s *Service, f *fakeHub, call ToolCall, allow bool) speedToolOutcome11141 {
	t.Helper()
	call.Arguments = json.RawMessage(strings.TrimSpace(string(call.Arguments)))
	result := make(chan proto.ToolResult, 1)
	go func() { result <- s.Tool(context.Background(), call) }()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	for {
		if questions := s.pendingQuestions(); len(questions) == 1 {
			q := questions[0]
			out := speedToolOutcome11141{card: &q, startsBeforeAnswer: len(startsOf(f))}
			raw, err := json.Marshal(proto.Resolution{Allow: &allow})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Action(context.Background(), Action{Op: "answer", InteractionID: q.ID, Answer: raw}); err != nil {
				t.Fatal(err)
			}
			select {
			case out.result = <-result:
				return out
			case <-timeout.C:
				t.Fatal("tool did not return after its card was answered")
			}
		}
		select {
		case res := <-result:
			return speedToolOutcome11141{result: res}
		case <-tick.C:
		case <-timeout.C:
			t.Fatal("tool neither returned nor showed its approval card")
		}
	}
}

func TestAgentResumeSpeedRefused11141(t *testing.T) {
	for _, method := range []string{"agents.start_params", "agents.resume_params"} {
		t.Run(method, func(t *testing.T) {
			f := newFakeHub()
			f.launcherList = []proto.Launcher{{Name: "codex", Agent: "codex"}}
			s := newTestService(t, f)
			setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.codex"})
			var err error
			switch method {
			case "agents.start_params":
				_, err = s.AgentStartParams(context.Background(), AgentStartParams{MachineID: "box",
					Params: map[string]any{"resume_session_id": "old-session", "speed": "fast"}})
			case "agents.resume_params":
				_, err = s.AgentResumeParams(context.Background(), AgentResumeParams{MachineID: "box", SessionID: "old-session",
					Params: map[string]any{"text": "continue", "speed": "fast"}})
			}
			if err == nil {
				t.Fatal("a resume accepted faster speed")
			}
			if len(startsOf(f)) != 0 || len(s.pendingQuestions()) != 0 {
				t.Fatalf("resume refusal started or asked: starts %v cards %v", startsOf(f), s.pendingQuestions())
			}
		})
	}
}
