package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

func TestDispatchRefusesAssistantWorkspace(t *testing.T) {
	for _, cwd := range []string{"~/.persona/assistant", "~/" + compat.StateDir + "/assistant", "/home/me/.persona/assistant/.", "/home/me/" + compat.StateDir + "/assistant/../assistant", "/home/me/.persona/assistant-m-abc", "/state/assistant", "/state/assistant-m-abc"} {
		t.Run(cwd, func(t *testing.T) {
			s, f := newTaskService(t)
			f.devices = []Device{{ID: "box", Home: "/home/me", DataDir: "/state", Online: true, Reachable: true}}
			args := map[string]any{"role": "worker", "title": "Inspect project", "prompt": "Inspect the source", "machine": "box", "cwd": cwd}
			raw, _ := json.Marshal(map[string]any{"tasks": []any{args}})
			_, err := s.runTool(context.Background(), "server", "conv9", "task_plan", raw)
			var message *i18n.Message
			if !errors.As(err, &message) || message.Key != "rpc-errors.agent_assistant_workspace" {
				t.Fatalf("expected readable workspace refusal, got %v", err)
			}
			if len(f.starts) != 0 || len(f.worktrees) != 0 {
				t.Fatalf("dispatch had side effects: starts=%v worktrees=%v", f.starts, f.worktrees)
			}
		})
	}
}
