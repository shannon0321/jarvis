package sessioncap

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

func TestSupervisorDeclaresItsScopedToolsInTheirOriginalOrder(t *testing.T) {
	t.Parallel()
	profile := SupervisorProfile()
	policy := Builtin(Supervisor, nil)
	var names []string
	for _, tool := range profile.Tools() {
		names = append(names, tool.Name)
		if _, _, ok := policy.Select(tool.Name, nil, true); ok {
			t.Fatalf("work machine admitted supervisor tool %q", tool.Name)
		}
	}
	if !slices.Equal(names, policy.Order()) {
		t.Fatalf("supervisor tools %q, want %q", names, policy.Order())
	}
	if schema, _, ok := policy.Select("agent_send", nil, false); !ok || schema != "leader_agent_send" {
		t.Fatalf("supervisor agent_send: schema=%s allowed=%t", schema, ok)
	}
}

func TestLocalAssignmentCanNarrowAnExtensionRole(t *testing.T) {
	t.Parallel()
	home := roleHome(t, `{"id":"reviewer","extends":"extension_review","sessions":[{"machine_id":"desk","session_id":"review"}],
		"capabilities":{"deny_tools":["a2a_create"]},"schema_overrides":{"a2a_read":{"type":"object"}},"allow_on_work_node":false}`)
	contributed := json.RawMessage(`{"id":"extension_review","extends":"worker",
		"include_tags":["a2a","worker"],"allow_tools":["task_plan"],
		"interaction_routing":{"worker_questions":"owner_direct"},
		"sessions":[{"machine_id":"desk","session_id":"other"}]}`)
	p, err := Load(home, Session{"desk", "review"}, Builtin(Worker, nil), []json.RawMessage{contributed})
	if err != nil || !p.Custom() {
		t.Fatalf("load = %+v, %v", p, err)
	}
	if got := p.QuestionRoute(); got != OwnerDirect {
		t.Fatalf("route = %q, want %q", got, OwnerDirect)
	}
	if _, schema, ok := p.Select("a2a_read", []string{"a2a"}, false); !ok || string(schema) != `{"type":"object"}` {
		t.Fatalf("a2a_read: schema=%s allowed=%t", schema, ok)
	}
	for _, tc := range []struct {
		name, tag string
		work      bool
	}{
		{"a2a_create", "a2a", false}, {"task_plan", "assistant", false}, {"a2a_read", "a2a", true},
	} {
		if _, _, ok := p.Select(tc.name, []string{tc.tag}, tc.work); ok {
			t.Errorf("admitted %s (work node %t)", tc.name, tc.work)
		}
	}
	// The role is off on work computers, but no role takes a floor tool: the session can still report.
	if _, _, ok := p.Select("report_to_supervisor", []string{"worker"}, true); !ok {
		t.Error("the role took report_to_supervisor on a work computer")
	}
	other, err := Load(home, Session{"desk", "other"}, Builtin(Worker, nil), []json.RawMessage{contributed})
	if err != nil || other.Custom() {
		t.Fatalf("an extension assigned its role to a session: %+v, %v", other, err)
	}
}

func TestOneBrokenRoleFileLeavesEveryOtherRole(t *testing.T) {
	t.Parallel()
	home := roleHome(t, `{"id":"reviewer","extends":`) // cut off while it was written
	for _, role := range []Role{Main, Assistant, Supervisor, Worker, Guest} {
		p, err := Load(home, Session{"desk", "s"}, Builtin(role, nil), nil)
		if err != nil {
			t.Fatalf("%s: %v", role, err)
		}
		if skipped := p.Skipped(); p.Custom() || skipped == nil || !strings.Contains(skipped.Error(), "roles/reviewer.json") {
			t.Fatalf("%s: custom=%t skipped=%v", role, p.Custom(), skipped)
		}
	}
}

func TestARoleWhoseParentWasLeftOutStillNarrows(t *testing.T) {
	t.Parallel()
	home := roleHome(t, `{"id":"reviewer","extends":"base","sessions":[{"machine_id":"desk","session_id":"review"}],
		"deny_tools":["a2a_create"]}`)
	if err := os.WriteFile(filepath.Join(home, "roles", "base.json"), []byte(`{"id":"base",`), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := Load(home, Session{"desk", "review"}, Builtin(Worker, nil), []json.RawMessage{json.RawMessage(`[]`)})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := p.Select("a2a_create", []string{"a2a"}, false); ok || !p.Custom() {
		t.Fatalf("custom=%t a2a_create allowed=%t", p.Custom(), ok)
	}
	for _, left := range []string{"extension role:", "roles/base.json"} {
		if !strings.Contains(p.Skipped().Error(), left) {
			t.Errorf("skipped %v does not name %q", p.Skipped(), left)
		}
	}
}

func TestARoleLayerCannotTakeAFloorTool(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		role  Role
		tools []string
	}{
		{Main, []string{"persona_settings"}},
		{Supervisor, []string{"task_review", "report_to_supervisor", "ask_escalate", "interaction_answer"}},
		{Worker, []string{"report_to_supervisor"}},
	} {
		home := roleHome(t, `{"id":"reviewer","extends":"`+string(tc.role)+`","sessions":[{"machine_id":"desk","session_id":"review"}],
			"include_tags":["nothing"],"deny_tools":["`+strings.Join(tc.tools, `","`)+`"],"allow_on_work_node":false,
			"schema_overrides":{"`+tc.tools[0]+`":{"type":"object"}}}`)
		p, err := Load(home, Session{"desk", "review"}, Builtin(tc.role, nil), nil)
		if err != nil || !p.Custom() || p.Skipped() != nil {
			t.Fatalf("%s: custom=%t skipped=%v err=%v", tc.role, p.Custom(), p.Skipped(), err)
		}
		tags := []string{"assistant", "worker"}
		for _, name := range tc.tools {
			for _, workNode := range []bool{false, tc.role == Worker} {
				if _, schema, ok := p.Select(name, tags, workNode); !ok || schema != nil {
					t.Errorf("%s: %s (work node %t) allowed=%t schema=%s", tc.role, name, workNode, ok, schema)
				}
			}
		}
		if _, _, ok := p.Select("a2a_read", []string{"a2a"}, false); ok {
			t.Errorf("%s: the layer no longer narrows", tc.role)
		}
	}
	// The floor keeps what a built-in role has; it grants nothing to another.
	if _, _, ok := Builtin(Guest, nil).Select("persona_settings", []string{"assistant"}, false); ok {
		t.Error("a guest was given persona_settings")
	}
}

func TestAssignmentCannotChangeTheVerifiedRole(t *testing.T) {
	t.Parallel()
	// A role of another kind, and one that extends itself: both are told, and neither takes the session's own tools.
	for _, extends := range []string{"main", "reviewer"} {
		home := roleHome(t, `{"id":"reviewer","extends":"`+extends+`","sessions":[{"machine_id":"desk","session_id":"review"}],
			"allow_tools":["persona_settings"]}`)
		p, err := Load(home, Session{"desk", "review"}, Builtin(Worker, nil), nil)
		if err != nil || p.Role() != Worker || p.Skipped() == nil {
			t.Fatalf("%s: role=%s skipped=%v err=%v", extends, p.Role(), p.Skipped(), err)
		}
		if _, _, ok := p.Select("persona_settings", []string{"assistant"}, false); ok {
			t.Fatalf("%s: a worker was given the main conversation's tool", extends)
		}
		if _, _, ok := p.Select("report_to_supervisor", []string{"worker"}, false); !ok {
			t.Fatalf("%s: the worker lost its floor", extends)
		}
	}
}

func roleHome(t *testing.T, doc string) string {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, "roles")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "reviewer.json"), []byte(doc), 0600); err != nil {
		t.Fatal(err)
	}
	return home
}

func TestRoleEagerAndSupervisorDeferredTools(t *testing.T) {
	t.Parallel()
	profile := SupervisorProfile()
	var eager, deferred []string
	for _, tool := range profile.Tools() {
		if tool.DeferLoading {
			deferred = append(deferred, tool.Name)
		} else {
			eager = append(eager, tool.Name)
		}
	}
	if !slices.Equal(eager, assistantwire.ManagedSupervisorTools()) {
		t.Fatalf("supervisor eager tools = %v, want %v", eager, assistantwire.ManagedSupervisorTools())
	}
	if want := slices.Concat([]string{"machine_exec", "machines_list"}, assistantwire.ConditionTools, assistantwire.DecisionTools); !slices.Equal(deferred, want) {
		t.Fatalf("supervisor deferred tools = %v, want %v", deferred, want)
	}

	supEager := RoleEager(Supervisor)
	if supEager == nil {
		t.Fatal("RoleEager(Supervisor) = nil")
	}
	for _, name := range assistantwire.ManagedSupervisorTools() {
		if !supEager(name) {
			t.Errorf("RoleEager(Supervisor)(%q) = false, want true", name)
		}
	}
	for _, name := range assistantwire.ConditionTools {
		if supEager(name) {
			t.Errorf("RoleEager(Supervisor)(%q) = true, want false", name)
		}
	}

	workerEager := RoleEager(Worker)
	if workerEager == nil {
		t.Fatal("RoleEager(Worker) = nil")
	}
	if !workerEager("report_to_supervisor") {
		t.Error("RoleEager(Worker)(report_to_supervisor) = false, want true")
	}
	for _, name := range slices.Concat(assistantwire.ConditionTools, assistantwire.A2AToolNames) {
		if workerEager(name) {
			t.Errorf("RoleEager(Worker)(%q) = true, want false", name)
		}
	}

	for _, role := range []Role{Main, Assistant, Guest} {
		if RoleEager(role) != nil {
			t.Errorf("RoleEager(%q) != nil", role)
		}
	}
}
