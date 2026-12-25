package sessioncap

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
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
		{"a2a_create", "a2a", false}, {"task_plan", "assistant", false}, {"report_to_supervisor", "worker", true},
	} {
		if _, _, ok := p.Select(tc.name, []string{tc.tag}, tc.work); ok {
			t.Errorf("admitted %s (work node %t)", tc.name, tc.work)
		}
	}
	other, err := Load(home, Session{"desk", "other"}, Builtin(Worker, nil), []json.RawMessage{contributed})
	if err != nil || other.Custom() {
		t.Fatalf("an extension assigned its role to a session: %+v, %v", other, err)
	}
}

func TestAssignmentCannotChangeTheVerifiedRole(t *testing.T) {
	t.Parallel()
	home := roleHome(t, `{"id":"reviewer","extends":"main","sessions":[{"machine_id":"desk","session_id":"review"}]}`)
	if _, err := Load(home, Session{"desk", "review"}, Builtin(Worker, nil), nil); err == nil {
		t.Fatal("worker inherited the main conversation's profile")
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
