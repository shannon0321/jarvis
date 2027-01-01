package assistant

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/planwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestTaskPlanSchemaMatchesAcceptedTaskFields(t *testing.T) {
	type schema struct {
		AdditionalProperties *bool                      `json:"additionalProperties"`
		Properties           map[string]json.RawMessage `json:"properties"`
	}
	var top schema
	if err := json.Unmarshal(prompts.Tool("task_plan").InputSchema, &top); err != nil {
		t.Fatal(err)
	}
	var tasks struct {
		Items schema `json:"items"`
	}
	if err := json.Unmarshal(top.Properties["tasks"], &tasks); err != nil {
		t.Fatal(err)
	}
	for _, object := range []schema{top, tasks.Items} {
		if object.AdditionalProperties == nil || *object.AdditionalProperties {
			t.Fatal("task_plan must reject undeclared properties")
		}
	}
	wire := reflect.TypeFor[planwire.Task]()
	for i := range wire.NumField() {
		name := wire.Field(i).Tag.Get("json")
		if _, advertised := tasks.Items.Properties[name]; advertised != (name != "role" && name != "supervisor" && name != "part_of" && name != "workers" && name != "machine_policy" && name != "effects" && name != "phase") {
			t.Errorf("schema field %q advertised = %t", name, advertised) // The decoder still accepts legacy fields.
		}
		delete(tasks.Items.Properties, name)
	}
	for _, field := range []string{"tasks", "part_of", "group", "supervisor", "room_id", "room_task_id"} {
		if len(top.Properties[field]) == 0 {
			t.Errorf("task_plan is missing %q", field)
		}
		delete(top.Properties, field)
	}
	if len(top.Properties) != 0 || len(tasks.Items.Properties) != 0 {
		t.Fatalf("unexpected task_plan properties: top=%v, task=%v", top.Properties, tasks.Items.Properties)
	}
}

// Capture the JSON returned to the node, including deferred-loading metadata.
func TestGoldenMCPDiscovery(t *testing.T) {
	for _, mode := range []string{"assistant", "agent", "work", "leader"} {
		t.Run(mode, func(t *testing.T) {
			ft := newFleetTestOn(t, todoTestDB(t))
			ft.f.hello.Assistant.MachineID = "mac"
			params := map[string]any{"session_id": "ordinary"}
			switch mode {
			case "assistant":
				params["assistant"] = true
			case "work":
				ft.d.machines["mac"].trust = "work"
			case "leader":
				params = map[string]any{"leader_only": true}
			}
			raw, err := json.Marshal(params)
			if err != nil {
				t.Fatal(err)
			}
			discover := func(locale i18n.Lang) []proto.Tool {
				setAgentLanguage(ft.f, string(locale))
				out, handled, err := ft.s.NodeRequest(i18n.With(t.Context(), locale), "mac", "mcp.tools", raw)
				if err != nil || !handled {
					t.Fatal(err, handled)
				}
				payload, err := json.Marshal(out)
				if err != nil {
					t.Fatal(err)
				}
				var response struct{ Tools []proto.Tool }
				if err := json.Unmarshal(payload, &response); err != nil || len(response.Tools) == 0 {
					t.Fatalf("empty or invalid discovery: %v", err)
				}
				return response.Tools
			}
			tools := discover(i18n.En)
			if chinese := discover(i18n.ZhHans); !reflect.DeepEqual(tools, chinese) {
				t.Fatal("locale changed the tool declarations")
			}
			if mode == "assistant" && !toolListed(tools, "task_plan") || mode == "agent" && !toolListed(tools, "a2a_create") {
				t.Fatalf("%s discovery is missing a required tool", mode)
			}
			payload, err := json.MarshalIndent(tools, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			golden(t, "mcp_language."+mode+".en", string(payload))
		})
	}
}

func TestProfileChangeInvalidatesDiscoveryCursor(t *testing.T) {
	s, f := newQuietService(t)
	before, changed := s.mcpChanges.snapshot()
	f.mu.Lock()
	f.hello.Locale = "en"
	f.mu.Unlock()
	s.ProfileChanged(context.Background())
	select {
	case <-changed:
	default:
		t.Fatal("tool watch was not invalidated")
	}
	after, _ := s.mcpChanges.snapshot()
	if after == before {
		t.Fatal("profile change kept stale revision")
	}
}
