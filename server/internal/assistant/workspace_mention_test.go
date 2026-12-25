package assistant

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// workspaceTag is the block the web's @ menu writes for a workspace (web/src/lib/mentions.ts workspaceContext).
const workspaceTag = `<persona-context kind="workspace" title="weather" url="" machine="box" cwd="/code/weather" branch="main">
Workspace: weather
Computer: box
Folder: /code/weather
</persona-context>`

func mentionEnv(t *testing.T) (*Service, *fakeHub) {
	t.Helper()
	f := newFakeHub().withMachine()
	now := time.Now().UTC()
	f.setSessions("box",
		proto.Session{SessionID: "old", Title: "Old work", Cwd: "/code/weather", Agent: "claude", Status: proto.StatusIdle, UpdatedAt: now.Add(-time.Hour)},
		proto.Session{SessionID: "ios", Title: "Fix login", Cwd: "/code/weather/ios", Agent: "codex", Status: proto.StatusWorking, UpdatedAt: now},
		proto.Session{SessionID: "other", Title: "Elsewhere", Cwd: "/code/weatherman", Status: proto.StatusIdle, UpdatedAt: now},
		proto.Session{SessionID: "me", Title: "Assistant", Cwd: "/code/weather", Assistant: true, UpdatedAt: now})
	s := newServiceWithStore(t, f)
	return s, f
}

// Messages to the assistant's conversations go through SendParams: the block there is filled in before the node gets it.
func TestSendParamsFillsWorkspaces(t *testing.T) {
	s, f := mentionEnv(t)
	f.setSessions("server", proto.Session{SessionID: "side", Assistant: true})
	p, err := s.SendParams(context.Background(), SendParams{MachineID: "server", SessionID: "side", Params: map[string]any{"text": workspaceTag + "\n\nhi"}})
	if err != nil {
		t.Fatal(err)
	}
	if text, _ := p["text"].(string); !strings.Contains(text, "cwd to /code/weather") || !strings.HasSuffix(text, "\n\nhi") {
		t.Fatalf("send params text:\n%s", text)
	}
}

// The block for a mentioned workspace (prompts/assistant/workspace_mention.md), every part present.
func TestGoldenWorkspaceMention(t *testing.T) {
	golden(t, "workspace_mention", prompts.RenderWorkspaceMention(prompts.WorkspaceMention{
		Title: "weather", Machine: "box", MachineName: "Work laptop", Cwd: "/code/weather", Branch: "main", Online: false,
		Sessions: []prompts.WorkspaceSession{
			{Title: "Fix login", Agent: "codex", Status: "working", When: "11-06 09:30", ID: "ios", Cwd: "/code/weather/ios"},
			{Title: "Old work", Agent: "claude", Status: "idle", When: "11-05 18:02", ID: "old"},
		},
	}))
}
