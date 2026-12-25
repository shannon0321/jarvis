package mcpserver

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/sessioncap"
	"github.com/shannon0321/jarvis/server/internal/assistant/toolreg"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/toolpriority"
)

func TestKnowledgeDeclarationsFitWithTaskTools(t *testing.T) {
	t.Parallel()
	var s toolSnapshot
	names := []string{"todo_get", "todo_list", "task_plan", "task_review", "agent_read", "agent_send"}
	for _, name := range append(names, prompts.KnowledgeTools...) {
		def := prompts.Tool(name)
		s.Tools = append(s.Tools, declaration{Name: name, Description: def.Description, InputSchema: def.InputSchema, deferred: name == "knowledge_scan"})
	}
	for _, agy := range []bool{false, true} {
		catalog := new(progressiveCatalog)
		if agy {
			s.Tools = append(s.Tools, declaration{Name: "filler", Description: "Large schema", InputSchema: map[string]any{"type": "object", "description": strings.Repeat("x", toolpriority.AgyDeclareBytes)}})
		}
		shown, exposed := catalog.declarations(s, agy)
		raw, _ := json.Marshal(shown)
		if !exposed || agy && len(raw) > toolpriority.AgyDeclareBytes {
			t.Fatalf("gateway=%v size=%d", exposed, len(raw))
		}
		listed := toolSnapshot{Tools: shown}
		for _, name := range append(names, prompts.KnowledgeTools...) {
			if (findTool(listed, name) != nil) != (name != "knowledge_scan") {
				t.Errorf("incorrect declaration of %s (agy=%v)", name, agy)
			}
		}
		catalog.load(s, []string{"knowledge_scan"}, agy)
		after, _ := catalog.declarations(s, agy)
		if !agy && findTool(toolSnapshot{Tools: after}, "knowledge_scan") == nil {
			t.Error("scan not loaded")
		}
	}
}

func TestKnowledgeAgyRoleCatalogBudgets(t *testing.T) {
	t.Parallel()
	registry := toolreg.New(toolreg.BuiltinProviders(nil)...)
	for _, role := range []sessioncap.Role{sessioncap.Main, sessioncap.Assistant, sessioncap.Supervisor, sessioncap.Worker} {
		session := toolreg.Session{Policy: sessioncap.Builtin(role, nil), Knowledge: true}
		all := registry.Catalog(session, nil)
		tools := toolreg.MarkLoading(registry, all, toolreg.Loading{LoadAll: true})
		var s toolSnapshot
		for _, tool := range tools {
			s.Tools = append(s.Tools, declaration{Name: tool.Name, Description: tool.Description, InputSchema: tool.InputSchema, deferred: tool.DeferLoading})
		}
		shown, exposed := new(progressiveCatalog).declarations(s, true)
		raw, err := json.Marshal(shown)
		if err != nil || !exposed || len(raw) > toolpriority.AgyDeclareBytes {
			t.Fatalf("%s: gateway %v, bytes %d, err %v", role, exposed, len(raw), err)
		}
		listed := toolSnapshot{Tools: shown}
		for _, name := range prompts.KnowledgeTools {
			if findTool(s, name) == nil || (findTool(listed, name) != nil) != prompts.KnowledgeEager(name) {
				t.Errorf("%s: unexpected projection of %s", role, name)
			}
		}
		t.Logf("%s: %d tools, %d/%d bytes", role, len(all), len(raw), toolpriority.AgyDeclareBytes)
	}
}
