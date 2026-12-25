package compat

import (
	"net/http"
	"reflect"
	"testing"
)

func TestInstalledServiceAndProbeBytesStayStable(t *testing.T) {
	for _, test := range []struct{ name, got, want string }{
		{"node label", NodeLabel, "com.jarvis.node"},
	} {
		if test.got != test.want {
			t.Fatalf("%s changed: got %q, want %q", test.name, test.got, test.want)
		}
	}
}

func TestHeaderAliasesAndConflicts(t *testing.T) {
	h := http.Header{"X-Jarvis-Op-Id": {"11111111-2222-4333-8444-555555555555"}}
	if Header(h, "X-Persona-Op-Id") == "" {
		t.Fatal("baseline header ignored")
	}
	SetHeader(h, "X-Persona-Op-Id", "same")
	if h.Get("X-Jarvis-Op-Id") != "same" || HeaderConflict(h, "X-Persona-Op-Id") {
		t.Fatal(h)
	}
	h.Set("X-Jarvis-Op-Id", "different")
	if !HeaderConflict(h, "X-Persona-Op-Id") {
		t.Fatal("conflicting receipt accepted")
	}
	DelHeader(h, "X-Persona-Op-Id")
	if h.Get("X-Jarvis-Op-Id") != "" || h.Get("X-Persona-Op-Id") != "" {
		t.Fatal("alias survived sanitization")
	}
}
func TestOnlyExactContextTagsAreProjected(t *testing.T) {
	in := `<persona-context kind="context">Persona project</persona-context><persona-file path="x"/><persona-contextual>Keep</persona-contextual>`
	expected := `<jarvis-context kind="context">Persona project</jarvis-context><jarvis-file path="x"/><persona-contextual>Keep</persona-contextual>`
	if out := LegacyContextTags(in); out != expected {
		t.Fatal(out)
	}
}
func TestOnlyKnownWireIdentitiesHaveLegacyAliases(t *testing.T) {
	for _, tc := range []struct {
		project     func(string) string
		value, want string
	}{
		{LegacyTool, "persona_settings", SettingsTool},
		{LegacyTool, "persona_custom", "persona_custom"},
		{LegacyURL, "persona://pair", "jarvis://pair"},
		{LegacyURL, "https://example.com/persona://", "https://example.com/persona://"},
		{LegacyLook, "persona-visor", "jarvis"},
		{LegacyLook, "persona-custom", "persona-custom"},
	} {
		if got := tc.project(tc.value); got != tc.want {
			t.Errorf("%q became %q, want %q", tc.value, got, tc.want)
		}
	}
}

func TestMCPRegistrationPolicy(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		name := "persona"
		if legacy {
			name = "legacy"
		}
		t.Run(name, func(t *testing.T) {
			env := map[string]string{"PERSONA_SESSION_ID": "same", "JARVIS_SESSION_ID": "stale", "PERSONA_GUEST": "", "JARVIS_GUEST": "1"}
			builtin := map[string]any{"command": "fixture", "env": env}
			extension := map[string]any{"command": "other", "env": map[string]string{"PERSONA_GUEST": "extension"}}
			servers := MCPRegistrationServers(map[string]any{"persona": builtin, "extension": extension}, legacy)
			wantCount := 2
			if legacy {
				wantCount++
			}
			if len(servers) != wantCount || !reflect.DeepEqual(servers["persona"], builtin) || !reflect.DeepEqual(servers["extension"], extension) {
				t.Fatalf("unexpected MCP servers: %v", servers)
			}
			if alias, ok := servers[MCPServer]; ok != legacy || legacy && !reflect.DeepEqual(alias, builtin) {
				t.Fatalf("legacy handler = %v (%v), want enabled=%v", alias, ok, legacy)
			}
			mirrored := builtin["env"].(map[string]string)
			if mirrored["JARVIS_SESSION_ID"] != "same" || mirrored["JARVIS_GUEST"] != "" || env["JARVIS_SESSION_ID"] != "stale" {
				t.Fatalf("process environment precedence or input changed: %v / %v", mirrored, env)
			}
			if len(extension["env"].(map[string]string)) != 1 {
				t.Fatal("extension environment was aliased")
			}
			wantTools := []string{"mcp__persona__lark_agent_reply", "mcp__persona__ask_user"}
			if legacy {
				wantTools = []string{"mcp__persona__lark_agent_reply", "mcp__jarvis__lark_agent_reply", "mcp__persona__ask_user", "mcp__jarvis__ask_user"}
			}
			if got := MCPAllowedToolNames([]string{"lark_agent_reply", "ask_user"}, legacy); !reflect.DeepEqual(got, wantTools) {
				t.Fatalf("allowed tools = %v, want %v", got, wantTools)
			}
			if got := MCPToolNames([]string{"ask_user"}); !reflect.DeepEqual(got, []string{"mcp__persona__ask_user", "mcp__jarvis__ask_user"}) {
				t.Fatalf("historical tool recognition narrowed: %v", got)
			}
		})
	}
}
