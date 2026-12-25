package assistant

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func toolListed(tools []proto.Tool, name string) bool {
	for _, t := range tools {
		if t.Name == name {
			return true
		}
	}
	return false
}

// The tasks older versions kept in the settings still count toward an Agent's launch limit (a2a_create checks the same
// limit). An Agent another one started is a peer and may start Agents of its own.
func TestSavedDispatchedTasksStillLimitNewLaunches(t *testing.T) {
	f := newFakeHub()
	f.sessions["mac"] = []proto.Session{{SessionID: "caller-0001", Status: proto.StatusWorking}}
	f.sessions["box"] = []proto.Session{{SessionID: "s1", Status: proto.StatusWorking}}
	f.settings = &Settings{Timezone: "UTC"}
	store := &memStore{}
	tasks := slices.Repeat([]dispatchTask{{FromMachine: "mac", FromSession: "caller-0001", Machine: "box", Session: "s1", At: time.Now()}}, agents.DefaultSpawnFanout)
	if err := store.PutSetting(t.Context(), dispatchSettingKey, tasks); err != nil {
		t.Fatal(err)
	}
	s := newServiceOn(t, f, store)
	err := s.agents.CheckSpawnCapacity(context.Background(), agents.Ref{Machine: "mac", Session: "caller-0001"}, "", agents.DefaultSpawnFanout, time.Now())
	if err == nil || !strings.Contains(err.Error(), "the limit is 4") {
		t.Fatalf("a launch beside a working one: %v", err)
	}
	f.sessions["box"][0].Status = proto.StatusDone
	if err := s.agents.CheckSpawnCapacity(context.Background(), agents.Ref{Machine: "mac", Session: "caller-0001"}, "", agents.DefaultSpawnFanout, time.Now()); err != nil {
		t.Fatalf("a launch after one stopped: %v", err)
	}
	if err := s.agents.CheckSpawnCapacity(context.Background(), agents.Ref{Machine: "box", Session: "s1"}, "", agents.DefaultSpawnFanout, time.Now()); err != nil {
		t.Fatalf("an Agent another one started, launching: %v", err)
	}
}

// resultText is a tool result's text.
func resultText(res proto.ToolResult) string {
	if len(res.Content) == 0 {
		return ""
	}
	return res.Content[0].Text
}
