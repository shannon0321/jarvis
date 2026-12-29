package assistant

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/tooldocs"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

func TestToolInfoCoversEagerLazyRolesPermissionsAndLocalOverrides(t *testing.T) {
	database := todoTestDB(t)
	s, f := newQuietServiceOn(t, database)
	s.SetExtensions(leanBudgetExt{})
	rulesKnowledge(t, s)
	localDir := t.TempDir()
	s.toolDocs = tooldocs.New(tooldocs.Options{LocalDir: localDir})
	ctx := t.Context()

	call := func(machine, session string, assistant bool, args string) (string, bool) {
		t.Helper()
		res := s.mcpCall(ctx, machine, session, "tool_info", json.RawMessage(args), assistant)
		if len(res.Content) == 0 {
			return "", res.IsError
		}
		return res.Content[0].Text, res.IsError
	}

	// 1. Main inspects eager tool (level 1: role-specific schema + core guide + topics) and level 2 topic.
	out, isErr := call("server", "conv1", true, `{"name":"persona_settings"}`)
	if isErr || !strings.Contains(out, `"sync"`) || !strings.Contains(out, "## Core Guide") || !strings.Contains(out, "`launchers-and-models`:") {
		t.Fatalf("Main tool_info(persona_settings): isErr=%v\n%s", isErr, out)
	}
	out, isErr = call("server", "conv1", true, `{"name":"task_plan","topic":"models-and-placement"}`)
	if isErr || !strings.Contains(out, "<launcher>/<model>") {
		t.Fatalf("Main tool_info(task_plan, models-and-placement): isErr=%v\n%s", isErr, out)
	}

	// 2. Main inspects lazy tools (watch_register, browser_run, persona_call) and Antigravity-spelled names.
	for _, tc := range []struct{ args, want string }{
		{`{"name":"watch_register"}`, `"subject"`},
		{`{"name":"watch_register","topic":"watch-specs-and-states"}`, `"subject": "session_id"`},
		{`{"name":"browser_run"}`, "browser-automation"},
		{`{"name":"persona_call"}`, "discovery-and-invocation"},
		{`{"name":"mcp_persona_task_plan"}`, "# task_plan"},
	} {
		out, isErr = call("server", "conv1", true, tc.args)
		if isErr || !strings.Contains(out, tc.want) {
			t.Errorf("Main tool_info(%s): isErr=%v want %q\n%s", tc.args, isErr, tc.want, out)
		}
	}

	// 3. Reject unknown fields (no describe boolean switch on tool_info).
	out, isErr = call("server", "conv1", true, `{"name":"task_plan","describe":true}`)
	if !isErr || !strings.Contains(out, "unknown field") {
		t.Fatalf("tool_info must reject unknown describe field: isErr=%v out=%q", isErr, out)
	}

	// 4. Supervisor receives its role-scoped schema (leader_agent_send) and cannot inspect unauthorized Main tools.
	root := startTaskLeader(t, s, f)
	supSession := root.Agents[0].SessionID
	out, isErr = call("box", supSession, false, `{"name":"agent_send"}`)
	if isErr || !strings.Contains(out, `"next_check_in"`) {
		t.Fatalf("Supervisor tool_info(agent_send) should return leader schema: isErr=%v\n%s", isErr, out)
	}
	out, isErr = call("box", supSession, false, `{"name":"persona_settings"}`)
	if !isErr || !strings.Contains(out, "not available in this session") || strings.Contains(out, "standing_authorizations") {
		t.Fatalf("Supervisor must not inspect unauthorized persona_settings: isErr=%v\n%s", isErr, out)
	}

	// 5. Worker can inspect authorized tools (report_to_supervisor, watch_register, a2a_send) and gets teaching errors for unauthorized tools.
	out, isErr = call("box", "worker-doc-test", false, `{"name":"report_to_supervisor"}`)
	if isErr || !strings.Contains(out, `"criteria"`) || !strings.Contains(out, "`reporting-and-criteria`:") {
		t.Fatalf("Worker tool_info(report_to_supervisor): isErr=%v\n%s", isErr, out)
	}
	out, isErr = call("box", "worker-doc-test", false, `{"name":"task_plan"}`)
	if !isErr || !strings.Contains(out, "not available in this session") || !strings.Contains(out, "report_to_supervisor") || strings.Contains(out, "persona_settings") {
		t.Fatalf("Worker unauthorized tool_info(task_plan) leaked or missed teaching error: isErr=%v\n%s", isErr, out)
	}

	// 6. Owner tool_policy deny produces disabled-by-policy error without leaking docs.
	policyDoc := `{"version":1,"roles":{"main":{"deny":["agent_archive"]}}}`
	if _, err := database.CommitExtensionBrick(ctx, managerstore.BrickPolicy, "roles", policyDoc, 0); err != nil {
		t.Fatal(err)
	}
	out, isErr = call("server", "conv1", true, `{"name":"agent_archive"}`)
	if !isErr || out != `"agent_archive" is disabled by the owner's tool policy.` {
		t.Fatalf("disabled tool should return policy refusal: isErr=%v out=%q", isErr, out)
	}

	// 7. Unknown topic returns teaching error listing valid topics.
	out, isErr = call("server", "conv1", true, `{"name":"task_plan","topic":"missing-topic"}`)
	if !isErr || !strings.Contains(out, "Unknown topic") || !strings.Contains(out, "dispatch-shapes") {
		t.Fatalf("unknown topic error: isErr=%v out=%q", isErr, out)
	}

	// 8. Local overlay directory (~/.persona/tool_docs) adds a live topic without recompiling.
	refDir := filepath.Join(localDir, "task_plan", "references")
	if err := os.MkdirAll(refDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(refDir, "local-playbook.md"), []byte("---\nsummary: Live local operational note.\n---\n\nAlways tag canary builds.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, isErr = call("server", "conv1", true, `{"name":"task_plan"}`)
	if isErr || !strings.Contains(out, "`local-playbook`: Live local operational note.") {
		t.Fatalf("local overlay topic missing from level 1: isErr=%v\n%s", isErr, out)
	}
	out, isErr = call("server", "conv1", true, `{"name":"task_plan","topic":"local-playbook"}`)
	if isErr || !strings.Contains(out, "Always tag canary builds.") {
		t.Fatalf("local overlay topic missing from level 2: isErr=%v\n%s", isErr, out)
	}

	// 9. WorkNode worker keeps tool_info for its allowed tools and cannot inspect denied personal tools.
	f.devices = append(f.devices, Device{ID: "workbox", Name: "workbox", Online: true, Reachable: true})
	f.hello.Assistant.WorkMachines = []string{"workbox"}
	out, isErr = call("workbox", "work-agent", false, `{"name":"report_to_supervisor"}`)
	if isErr || !strings.Contains(out, "# report_to_supervisor") {
		t.Fatalf("WorkNode worker tool_info(report_to_supervisor): isErr=%v\n%s", isErr, out)
	}
	out, isErr = call("workbox", "work-agent", false, `{"name":"a2a_send"}`)
	if !isErr || !strings.Contains(out, "not available in this session") {
		t.Fatalf("WorkNode worker should not inspect personal a2a_send: isErr=%v\n%s", isErr, out)
	}
}
