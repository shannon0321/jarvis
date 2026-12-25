package agyruntime

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestLiveACPToolCallUpdatesActivityAndClearsOnReplyAndTurnEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent := f.started(t, nil)
		prompt := f.prompted(t, agent, id, "Check code", "message-1", 0)

		agent.update(t, map[string]any{
			"sessionUpdate": acp.UpdateToolCall,
			"toolCallId":    "call-test",
			"name":          "run_command",
			"kind":          "execute",
			"status":        acp.ToolInProgress,
			"rawInput":      map[string]any{"CommandLine": "go test ./internal/node"},
		})
		synctest.Wait()
		s := f.session(id)
		if s.Activity != "在跑测试" || s.ActivityAt == nil {
			t.Fatalf("after run_command: activity=%q at=%v", s.Activity, s.ActivityAt)
		}
		firstAt := *s.ActivityAt

		time.Sleep(2 * time.Second)
		agent.update(t, map[string]any{
			"sessionUpdate": acp.UpdateToolCall,
			"toolCallId":    "call-read",
			"name":          "read_file",
			"kind":          "read",
			"status":        acp.ToolInProgress,
			"rawInput":      map[string]any{"Path": "/work/live_work.go"},
		})
		synctest.Wait()
		s = f.session(id)
		if s.Activity != "在读 live_work.go" || s.ActivityAt == nil || !s.ActivityAt.After(firstAt) {
			t.Fatalf("after parallel read_file: activity=%q at=%v (first=%v)", s.Activity, s.ActivityAt, firstAt)
		}

		// Completing the second call reverts Activity to the still-running first call (note: call-test was backgrounded by call-read? Only run_command is backgrounded!).
		// Here call-test was a run_command so call-read backgrounded it; test two non-command parallel tools as well.
		agent.update(t, map[string]any{
			"sessionUpdate": acp.UpdateToolCallUpdate,
			"toolCallId":    "call-read",
			"status":        acp.ToolCompleted,
		})
		synctest.Wait()
		if s = f.session(id); s.Activity != "在读 live_work.go" {
			t.Fatalf("while thinking after read_file: activity=%q", s.Activity)
		}

		// Two foreground non-command tools running concurrently revert cleanly when the newer finishes first.
		agent.update(t, map[string]any{
			"sessionUpdate": acp.UpdateToolCall,
			"toolCallId":    "call-grep",
			"name":          "grep_search",
			"status":        acp.ToolInProgress,
			"rawInput":      map[string]any{"Query": "liveWork"},
		})
		synctest.Wait()
		grepAt := *f.session(id).ActivityAt
		time.Sleep(time.Second)
		agent.update(t, map[string]any{
			"sessionUpdate": acp.UpdateToolCall,
			"toolCallId":    "call-edit",
			"name":          "edit_file",
			"status":        acp.ToolInProgress,
			"rawInput":      map[string]any{"Path": "/work/usage.go"},
		})
		synctest.Wait()
		if s = f.session(id); s.Activity != "在改 usage.go" {
			t.Fatalf("parallel edit_file: activity=%q", s.Activity)
		}
		agent.update(t, map[string]any{
			"sessionUpdate": acp.UpdateToolCallUpdate,
			"toolCallId":    "call-edit",
			"status":        acp.ToolCompleted,
		})
		synctest.Wait()
		if s = f.session(id); s.Activity != "在搜 liveWork" || s.ActivityAt == nil || !s.ActivityAt.Equal(grepAt) {
			t.Fatalf("reverted to grep_search: activity=%q at=%v want=%v", s.Activity, s.ActivityAt, grepAt)
		}

		// Reply text clears Activity.
		agent.chunk(t, acp.UpdateAgentChunk, "Finished inspecting.")
		synctest.Wait()
		if s = f.session(id); s.Activity != "" || s.ActivityAt != nil {
			t.Fatalf("after reply chunk: activity=%q at=%v", s.Activity, s.ActivityAt)
		}

		// A tool call left at turn end is cleared when the turn finishes.
		agent.update(t, map[string]any{
			"sessionUpdate": acp.UpdateToolCall,
			"toolCallId":    "call-final",
			"name":          "view_file",
			"status":        acp.ToolInProgress,
			"rawInput":      map[string]any{"AbsolutePath": "/work/main.go"},
		})
		synctest.Wait()
		if s = f.session(id); s.Activity != "在读 main.go" {
			t.Fatalf("before turn end: activity=%q", s.Activity)
		}
		agent.reply(t, prompt.ID, map[string]any{"stopReason": acp.StopEndTurn, "usage": map[string]int{"totalTokens": 10}})
		synctest.Wait()
		if s = f.session(id); s.Status != proto.StatusIdle || s.Activity != "" || s.ActivityAt != nil {
			t.Fatalf("after turn end: status=%q activity=%q at=%v", s.Status, s.Activity, s.ActivityAt)
		}
	})
}

func TestConcurrentSubagentSpawnsIsolateRolesAndTrackForwardedStepsAndLastTool(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent := f.started(t, nil)
		prompt := f.prompted(t, agent, id, "Investigate in parallel", "message-1", 0)

		const (
			childA = "11111111-2222-4333-8444-555555555551"
			childB = "11111111-2222-4333-8444-555555555552"
		)

		// Launch two concurrent subagents before either returns or forwards tool calls.
		agent.update(t, map[string]any{
			"sessionUpdate": acp.UpdateToolCall,
			"toolCallId":    "spawn-a",
			"name":          "invoke_subagent",
			"status":        acp.ToolInProgress,
			"rawInput":      map[string]any{"Role": "Codebase Researcher", "TypeName": "research"},
		})
		agent.update(t, map[string]any{
			"sessionUpdate": acp.UpdateToolCall,
			"toolCallId":    "spawn-b",
			"name":          "invoke_subagent",
			"status":        acp.ToolInProgress,
			"rawInput":      map[string]any{"Role": "Database Debugger", "TypeName": "self"},
		})
		// Complete out-of-order (B returns before A) with each child's conversation UUID.
		agent.update(t, map[string]any{
			"sessionUpdate": acp.UpdateToolCallUpdate,
			"toolCallId":    "spawn-b",
			"status":        acp.ToolCompleted,
			"rawOutput":     map[string]any{"conversationId": childB},
		})
		agent.update(t, map[string]any{
			"sessionUpdate": acp.UpdateToolCallUpdate,
			"toolCallId":    "spawn-a",
			"status":        acp.ToolCompleted,
			"content":       []map[string]any{{"type": "content", "content": map[string]any{"type": "text", "text": "Launched subagent " + childA}}},
		})

		// Forwarded tool calls for both children, including duplicate updates for the same toolCallId.
		agent.update(t, map[string]any{
			"sessionUpdate": acp.UpdateToolCall,
			"toolCallId":    childA + ":tc-1",
			"name":          "read_file",
			"status":        acp.ToolInProgress,
			"rawInput":      map[string]any{"Path": "/work/live_work.go"},
		})
		agent.update(t, map[string]any{
			"sessionUpdate": acp.UpdateToolCallUpdate,
			"toolCallId":    childA + ":tc-1",
			"status":        acp.ToolCompleted,
		})
		agent.update(t, map[string]any{
			"sessionUpdate": acp.UpdateToolCall,
			"toolCallId":    childA + ":tc-2",
			"name":          "grep_search",
			"status":        acp.ToolInProgress,
			"rawInput":      map[string]any{"Query": "applyWorkLocked"},
		})
		agent.update(t, map[string]any{
			"sessionUpdate": acp.UpdateToolCall,
			"toolCallId":    childB + ":tc-1",
			"name":          "run_command",
			"status":        acp.ToolInProgress,
			"rawInput":      map[string]any{"CommandLine": "go test ./internal/db"},
		})
		synctest.Wait()

		parent := f.session(id)
		if len(parent.Subagents) != 2 {
			t.Fatalf("parent subagents = %+v, want 2", parent.Subagents)
		}
		byID := make(map[string]proto.Subagent, 2)
		for _, a := range parent.Subagents {
			byID[a.ID] = a
		}
		a := byID[childA]
		if a.Description != "Codebase Researcher" || a.Type != "research" || !a.Running || a.StartedAt.IsZero() ||
			a.Steps != 2 || a.LastTool == nil || a.LastTool.Name != "grep_search" || a.LastTool.Summary != "在搜 applyWorkLocked" {
			t.Fatalf("child A subagent = %+v (lastTool=%+v)", a, a.LastTool)
		}
		b := byID[childB]
		if b.Description != "Database Debugger" || b.Type != "self" || !b.Running || b.StartedAt.IsZero() ||
			b.Steps != 1 || b.LastTool == nil || b.LastTool.Name != "run_command" || b.LastTool.Summary != "在跑测试" {
			t.Fatalf("child B subagent = %+v (lastTool=%+v)", b, b.LastTool)
		}

		// Standalone Model B child session rows also receive Title, StartedAt, and live Activity.
		rowA := f.session("agy-" + childA)
		startedA := (*proto.Session)(&rowA.sessionRow).StartedAt()
		if rowA.Title != "Codebase Researcher" || startedA.IsZero() || rowA.Status != proto.StatusWorking ||
			rowA.Activity != "在搜 applyWorkLocked" || rowA.ActivityAt == nil {
			t.Fatalf("child A row = title:%q started:%v status:%q activity:%q at:%v",
				rowA.Title, startedA, rowA.Status, rowA.Activity, rowA.ActivityAt)
		}
		rowB := f.session("agy-" + childB)
		startedB := (*proto.Session)(&rowB.sessionRow).StartedAt()
		if rowB.Title != "Database Debugger" || startedB.IsZero() || rowB.Status != proto.StatusWorking ||
			rowB.Activity != "在跑测试" || rowB.ActivityAt == nil {
			t.Fatalf("child B row = title:%q started:%v status:%q activity:%q at:%v",
				rowB.Title, startedB, rowB.Status, rowB.Activity, rowB.ActivityAt)
		}

		// Settling the turn preserves Steps/LastTool/Name on completed subagents and clears child Activity.
		agent.reply(t, prompt.ID, map[string]any{"stopReason": acp.StopEndTurn, "usage": map[string]int{"totalTokens": 12}})
		synctest.Wait()
		parent = f.session(id)
		for _, sub := range parent.Subagents {
			if sub.Running {
				t.Fatalf("subagent still running after turn end: %+v", sub)
			}
			if sub.ID == childA && (sub.Steps != 2 || sub.Description != "Codebase Researcher" || sub.LastTool == nil) {
				t.Fatalf("settled child A lost telemetry: %+v", sub)
			}
		}
		if rowA = f.session("agy-" + childA); rowA.Status != proto.StatusIdle || rowA.Activity != "" || rowA.ActivityAt != nil {
			t.Fatalf("settled child A row = status:%q activity:%q at:%v", rowA.Status, rowA.Activity, rowA.ActivityAt)
		}
	})
}

func TestForwardedSubagentToolBeforeSpawnCompletionCorrectsRoleOnResult(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent := f.started(t, nil)
		prompt := f.prompted(t, agent, id, "Concurrent spawns", "message-1", 0)

		const (
			childA = "22222222-3333-4444-8555-666666666661"
			childB = "22222222-3333-4444-8555-666666666662"
		)

		agent.update(t, map[string]any{
			"sessionUpdate": acp.UpdateToolCall,
			"toolCallId":    "spawn-1",
			"name":          "invoke_subagent",
			"status":        acp.ToolInProgress,
			"rawInput":      map[string]any{"Role": "Frontend Reviewer", "TypeName": "research"},
		})
		agent.update(t, map[string]any{
			"sessionUpdate": acp.UpdateToolCall,
			"toolCallId":    "spawn-2",
			"name":          "invoke_subagent",
			"status":        acp.ToolInProgress,
			"rawInput":      map[string]any{"Role": "Backend Auditor", "TypeName": "self"},
		})
		// Forwarded child tool arrives before either invoke_subagent finishes.
		agent.update(t, map[string]any{
			"sessionUpdate": acp.UpdateToolCall,
			"toolCallId":    childB + ":step-1",
			"name":          "read_file",
			"status":        acp.ToolInProgress,
			"rawInput":      map[string]any{"Path": "/work/decoder.go"},
		})
		// Authoritative invoke_subagent results bind spawn-2 -> childB and spawn-1 -> childA.
		agent.update(t, map[string]any{
			"sessionUpdate": acp.UpdateToolCallUpdate,
			"toolCallId":    "spawn-2",
			"status":        acp.ToolCompleted,
			"rawOutput":     map[string]any{"conversationId": childB},
		})
		agent.update(t, map[string]any{
			"sessionUpdate": acp.UpdateToolCallUpdate,
			"toolCallId":    "spawn-1",
			"status":        acp.ToolCompleted,
			"rawOutput":     map[string]any{"conversationId": childA},
		})
		synctest.Wait()

		if rowB := f.session("agy-" + childB); rowB.Title != "Backend Auditor" || rowB.Activity != "在读 decoder.go" {
			t.Fatalf("childB after authoritative bind = title:%q activity:%q", rowB.Title, rowB.Activity)
		}
		if rowA := f.session("agy-" + childA); rowA.Title != "Frontend Reviewer" {
			t.Fatalf("childA after authoritative bind = title:%q", rowA.Title)
		}
		agent.reply(t, prompt.ID, map[string]any{"stopReason": acp.StopEndTurn, "usage": map[string]int{"totalTokens": 4}})
		synctest.Wait()
	})
}
