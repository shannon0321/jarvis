package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/todo"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A tier edit with apply_to_idle_sessions moves the idle sessions of open tasks bound to that tier onto its new model,
// the supervisor's tier as much as the worker's, and leaves a busy one where it is; without it nothing running moves.
func TestATierEditMovesOnlyTheIdleSessionsBoundToItWhenAsked(t *testing.T) {
	ctx := context.Background()
	f := newFakeHub().withMachine()
	f.launcherList = []proto.Launcher{{Name: "fast", Model: "m-old"}}
	s := newTestService(t, f)
	putTierProfiles(t, s, "economy", map[string]ModelTier{
		"work": {Launcher: "fast", Model: "m-old"}, "supervisor-work": {Launcher: "fast", Model: "m-lead"},
	}, nil)
	idle, busy := todoWith(t, s, "Idle work", "w-idle", "lead-1"), todoWith(t, s, "Busy work", "w-busy", "")
	f.setSessions("server",
		proto.Session{SessionID: "w-idle", Launcher: "fast", Model: "m-old", Effort: "low", Status: proto.StatusIdle},
		proto.Session{SessionID: "lead-1", Launcher: "fast", Model: "m-lead", Status: proto.StatusIdle},
		proto.Session{SessionID: "w-busy", Launcher: "fast", Model: "m-old", Effort: "low", Status: proto.StatusWorking})
	set := func(value string) string {
		t.Helper()
		r := s.Tool(ctx, ToolCall{Name: "persona_settings", Arguments: json.RawMessage(`{"action":"set","key":"model_profiles.tiers","value":` + value + `}`),
			MachineID: "server", SessionID: "c1"})
		if r.IsError {
			t.Fatalf("%s: %s", value, r.Content[0].Text)
		}
		return r.Content[0].Text
	}
	if out := set(`{"tier":"work","effort":"low","profiles":["economy"]}`); strings.Contains(out, "Idle sessions") || len(modeCalls(f, "")) != 0 {
		t.Fatalf("a plain edit moved running sessions: %s", out)
	}
	out := set(`{"tier":"work","model":"m-new","profiles":["economy"],"apply_to_idle_sessions":true}`)
	if !strings.Contains(out, "moved to the new model: 1 (server/w-idle (worker of "+idle.ID+"))") || !strings.Contains(out, "w-busy (worker of "+busy.ID+"): busy") {
		t.Fatalf("worker tier: %s", out)
	}
	if calls := modeCalls(f, ""); len(calls) != 1 || calls[0]["session_id"] != "w-idle" || calls[0]["model"] != "m-new" || calls[0]["effort"] != "low" {
		t.Fatalf("session.modes calls: %v", calls)
	}
	out = set(`{"tier":"supervisor-work","model":"m-lead-2","profiles":["economy"],"apply_to_idle_sessions":true}`)
	if calls := modeCalls(f, "lead-1"); len(calls) != 1 || calls[0]["model"] != "m-lead-2" || !strings.Contains(out, "supervisor of "+idle.ID) {
		t.Fatalf("supervisor tier: %s %v", out, calls)
	}
}

// todoWith is an open to-do from c1 with worker session worker and, unless lead is empty, supervisor Agent lead.
func todoWith(t *testing.T, s *Service, title, worker, lead string) Todo {
	t.Helper()
	ctx := context.Background()
	it, err := s.createTodo(ctx, title, "Do it.", "c1", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.linkTodoAgentWithSource(ctx, it.ID, "server", worker, title, "", "fast", "", todo.SourceWorker, ""); err != nil {
		t.Fatal(err)
	}
	if lead != "" {
		if err := s.linkTodoAgentWithSource(ctx, it.ID, "server", lead, title, "", "fast", "", todo.SourceLeader, ""); err != nil {
			t.Fatal(err)
		}
	}
	return it
}

func TestBulkTierEditMovesOnlyChangedActiveBindingsAfterSave(t *testing.T) {
	f := newFakeHub().withMachine()
	f.launcherList = []proto.Launcher{{Name: "fast", Model: "old"}}
	s := newTestService(t, f)
	tiers := map[string]ModelTier{"work": {Launcher: "fast", Model: "old", Effort: "low"}, "supervisor-work": {Launcher: "fast", Model: "lead", Effort: "high"}}
	putTierProfiles(t, s, "economy", tiers, tiers)
	todoWith(t, s, "Work", "worker", "leader")
	f.setSessions("server", proto.Session{SessionID: "worker", Launcher: "fast", Model: "old", Effort: "low", Status: proto.StatusIdle},
		proto.Session{SessionID: "leader", Launcher: "fast", Model: "lead", Status: proto.StatusIdle})
	set := func(profile string, dryRun bool) string {
		t.Helper()
		args, _ := json.Marshal(map[string]any{"action": "set", "key": "model_profiles.tiers", "dry_run": dryRun,
			"value": map[string]any{"tiers": []string{"work", "supervisor-work"}, "model": "next", "profiles": []string{profile}, "apply_to_idle_sessions": true}})
		r := s.Tool(t.Context(), ToolCall{Name: "persona_settings", Arguments: args, MachineID: "server", SessionID: "c1"})
		if r.IsError {
			t.Fatal(r.Content[0].Text)
		}
		return r.Content[0].Text
	}
	set("economy", true)
	set("performance", false)
	if calls := modeCalls(f, ""); len(calls) != 0 {
		t.Fatalf("unexpected moves: %v", calls)
	}
	out := set("economy", false)
	calls := modeCalls(f, "")
	if len(calls) != 2 || calls[0]["session_id"] != "worker" || calls[0]["effort"] != "low" || calls[1]["session_id"] != "leader" || calls[1]["effort"] != "high" ||
		calls[0]["model"] != "next" || calls[1]["model"] != "next" || !strings.Contains(out, "moved to the new model: 2") || strings.Count(out, "receipt: ") != 1 {
		t.Fatalf("moves %v, result %s", calls, out)
	}
}

func TestTierBindingsRequireTheWorkersExactLaunch(t *testing.T) {
	f := newFakeHub().withMachine()
	s := newTestService(t, f)
	todoWith(t, s, "Review", "neon", "")
	f.setSessions("server", proto.Session{SessionID: "neon", Launcher: "agy", Model: "neon", Effort: "high", Status: proto.StatusIdle})
	bindings := s.tierBindings(t.Context(), map[string]ModelTier{"browser": {Launcher: "agy", Model: "browser-model", Effort: "high"}})
	if len(bindings) != 1 || bindings[0].Tier != "" {
		t.Fatalf("reviewer bound to browser: %+v", bindings)
	}
}
