package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/tooluse"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// adaptRecord gives s a tool record on a clock the test sets, with no store.
func adaptRecord(s *Service, now *time.Time) {
	s.toolUse = tooluse.New(tooluse.Host{Now: func() time.Time { return *now }, Logf: s.logf})
}

// asMainRuntime makes runtime the main chat's (callerRuntime), as the launcher setting says.
func asMainRuntime(t *testing.T, s *Service, runtime string) {
	t.Helper()
	setSettings(t, s, func(v *Settings) { v.Launcher = runtime })
	s.runtimeOfCalls.mu.Lock()
	s.runtimeOfCalls.at = time.Time{}
	s.runtimeOfCalls.mu.Unlock()
}

// With enough recorded use the main chat's runtime has its own core tools, and an assistant conversation's list marks
// the most called of them that fit the runtime's budget: of twelve tools of 5,000 bytes, called less and less, three
// on Antigravity (the room its MCP server's declaration budget leaves beside persona_call, each tool weighed as that
// server declares it), eleven on Claude Code (58,000), all on Codex, which loads every tool. A runtime with no
// ranking keeps the static list, which has none of them.
func TestAdaptiveCoreToolsFitTheRuntimesBudget(t *testing.T) {
	s := newTestService(t, newFakeHub().withMachine())
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	adaptRecord(s, &now)
	schema := json.RawMessage(`{"type":"object","properties":{}}`)
	var tools []proto.Tool
	for i := range 12 {
		name := fmt.Sprintf("t%02d", i+1)
		pad := 5000 - tooluse.DeclaredSize(name, "", schema)
		tools = append(tools, proto.Tool{Name: name, Description: strings.Repeat("x", pad), InputSchema: schema})
	}
	for _, runtime := range []string{"agy", "claude", "codex"} {
		for i, tool := range tools {
			for range 60 - 4*i {
				s.toolUse.Record(tooluse.Call{Tool: tool.Name, Runtime: runtime, OK: true})
			}
		}
	}
	for _, tc := range []struct {
		runtime string
		core    int
	}{{"agy", 3}, {"claude", 11}, {"codex", 12}} {
		asMainRuntime(t, s, tc.runtime)
		if _, err := s.toolUse.RefreshCore(ctx, tc.runtime, coreTools); err != nil {
			t.Fatal(err)
		}
		size := 0
		for i, tool := range s.withToolLoading(ctx, "", tools, true, nil) {
			rank := 0
			if i < tc.core {
				rank = i + 1
				_, weigh := tooluse.CoreBudget(tc.runtime)
				size += weigh(tool.Name, tool.Description, tool.InputSchema)
			}
			if tool.CoreRank != rank || tool.DeferLoading != (rank == 0) {
				t.Errorf("%s: %s ranked %d, deferred %v; want rank %d", tc.runtime, tool.Name, tool.CoreRank, tool.DeferLoading, rank)
			}
		}
		if budget, _ := tooluse.CoreBudget(tc.runtime); budget > 0 && size > budget {
			t.Errorf("%s: %d bytes of core tools, over its budget of %d", tc.runtime, size, budget)
		}
	}
}

// A new ranking persists without waking active MCP watches or moving the tool-list revision of running conversations.
func TestAdaptiveCoreToolsDoNotWakeRunningConversations(t *testing.T) {
	s := newFleetTest(t).s
	asMainRuntime(t, s, "claude")
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	adaptRecord(s, &now)
	for range 300 {
		s.toolUse.Record(tooluse.Call{Tool: "agent_read", Runtime: "claude", OK: true})
	}
	baseAsst, _ := s.mcpChanges.snapshotFor(true)
	baseAgent, _ := s.mcpChanges.snapshotFor(false)
	cursorBefore := s.toolsCursor(ctx, "mac", "o1", true, baseAsst)
	s.adaptToolUse(ctx, false)
	s.adaptToolUse(ctx, true)
	if nextAsst, _ := s.mcpChanges.snapshotFor(true); nextAsst != baseAsst {
		t.Fatal("adaptive ranking woke assistant tool watch")
	}
	if nextAgent, _ := s.mcpChanges.snapshotFor(false); nextAgent != baseAgent {
		t.Fatal("adaptive ranking woke agent tool watch")
	}
	if cursorAfter := s.toolsCursor(ctx, "mac", "o1", true, baseAsst); cursorAfter != cursorBefore {
		t.Fatalf("adaptive ranking mutated toolsCursor: %q -> %q", cursorBefore, cursorAfter)
	}
	if s.toolUse.CoreOrder("claude") == nil {
		t.Fatal("adaptive ranking was not persisted in toolUse")
	}
}

func TestAdaptiveRankingDoesNotWakeRunningSessionButAppliesToNewAndCompactedSessions(t *testing.T) {
	ft := newFleetTest(t)
	ft.f.hello.Assistant.MachineID = "mac"
	s := ft.s
	asMainRuntime(t, s, "claude")
	ctx := t.Context()
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	adaptRecord(s, &now)

	// Running session starts with the static ranking where schedule_followup is deferred.
	liveBefore := s.sessionMCPToolsSince(ctx, "mac", "main-live", true, false, "")
	rev, _ := liveBefore["revision"].(string)
	if rev == "" {
		t.Fatalf("missing initial revision: %+v", liveBefore)
	}
	liveToolsBefore := mcpToolList(t, s, "main-live", true, false)
	if !liveToolsBefore["schedule_followup"].DeferLoading || liveToolsBefore["schedule_followup"].CoreRank != 0 {
		t.Fatalf("expected schedule_followup to start deferred: %+v", liveToolsBefore["schedule_followup"])
	}

	// Record enough calls to produce an adaptive ranking where schedule_followup is promoted to core.
	for range 300 {
		for _, name := range []string{"schedule_followup", "list_followups", "machine_redeploy"} {
			s.toolUse.Record(tooluse.Call{Tool: name, Runtime: "claude", OK: true})
		}
	}

	events := guardHeartbeatEvents(t)
	watch := make(chan map[string]any, 1)
	go func() {
		watch <- s.sessionMCPToolsSince(ctx, "mac", "main-live", true, false, rev)
	}()
	requireWatchEvent(t, events, "wait")

	s.adaptToolUse(ctx, false)
	s.adaptToolUse(ctx, true)

	requireWatchEvent(t, events, "heartbeat")
	out := <-watch
	if out["unchanged"] != true || out["revision"] != rev {
		t.Fatalf("adaptive ranking woke running session or changed revision: %+v", out)
	}

	// Even if a fresh tool list is read for the still-running uncompacted session, its pinned ranking stays stable.
	liveToolsAfter := mcpToolList(t, s, "main-live", true, false)
	if liveToolsAfter["schedule_followup"].DeferLoading != liveToolsBefore["schedule_followup"].DeferLoading ||
		liveToolsAfter["schedule_followup"].CoreRank != liveToolsBefore["schedule_followup"].CoreRank {
		t.Fatalf("running session ranking drifted mid-session: before=%+v after=%+v", liveToolsBefore["schedule_followup"], liveToolsAfter["schedule_followup"])
	}

	// A new session picks up the persisted adaptive ranking immediately.
	freshTools := mcpToolList(t, s, "main-fresh", true, false)
	if freshTools["schedule_followup"].DeferLoading || freshTools["schedule_followup"].CoreRank == 0 {
		t.Fatalf("new session did not receive updated adaptive ranking: %+v", freshTools["schedule_followup"])
	}

	if tool := freshTools["machine_redeploy"]; !tool.DeferLoading || tool.CoreRank != 0 {
		t.Errorf("on-demand tool machine_redeploy entered the adaptive core: %+v", tool)
	}
	// The planning tools stay core under the learned ranking though it never saw most of them called.
	for _, name := range []string{"task_plan", "todo_list", "todo_create", "list_followups"} {
		if tool := freshTools[name]; tool.DeferLoading || tool.CoreRank == 0 {
			t.Errorf("planning tool %s left the adaptive core: %+v", name, tool)
		}
	}

	// After compaction recovery, the existing session releases its pin and reads the updated ranking.
	s.Context(ctx, ContextParams{MachineID: "mac", SessionID: "main-live", RecoveryID: "compact-1", RecoveryOnly: true})
	compactedTools := mcpToolList(t, s, "main-live", true, false)
	if compactedTools["schedule_followup"].DeferLoading || compactedTools["schedule_followup"].CoreRank == 0 {
		t.Fatalf("compacted session did not pick up updated adaptive ranking: %+v", compactedTools["schedule_followup"])
	}
}
