package extmgr

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// golden compares got with testdata/prompts/<name>.golden (UPDATE_GOLDEN=1 writes it).
func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", "prompts", name+".golden")
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%s: %v (UPDATE_GOLDEN=1 writes it)", name, err)
	}
	if got != string(want) {
		t.Errorf("%s differs from %s\n--- got ---\n%s\n--- want ---\n%s", name, path, got, want)
	}
}

// The MCP tools of the manager's the hub offers (hubConnectorTools: the connectors', Cua's, ego's and the
// subscriptions'), as they go over the wire (the golden is indented for reading). The hub lists them with its own (its mcp_tools goldens):
// tools for every agent, assistant_tools after the assistant's own.
func TestGoldenConnectorTools(t *testing.T) {
	h := newTestManager(t)
	show := func(assistant bool) string {
		raw, _ := json.Marshal(map[string]any{"assistant": assistant})
		out, err := testHubCall(context.Background(), h, hubConnectorTools, raw)
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		var wire struct {
			Tools          []proto.Tool `json:"tools"`
			AssistantTools []proto.Tool `json:"assistant_tools"`
		}
		if err := json.Unmarshal(b, &wire); err != nil {
			t.Fatal(err)
		}
		assertNoEmptyToolEnums(t, append(wire.Tools, wire.AssistantTools...))
		return string(b) + "\n"
	}
	register := func() { // the connectors as the manager registers them (Feishu's tools come from them)
		h.connectors = connector.NewRegistry(nil)
		h.registerConnectors()
	}
	register()
	golden(t, "connector_tools.assistant", show(true))
	golden(t, "connector_tools.agent", show(false))
}

func assertNoEmptyToolEnums(t *testing.T, tools []proto.Tool) {
	t.Helper()
	var walk func(node any, path string)
	walk = func(node any, path string) {
		obj, ok := node.(map[string]any)
		if !ok {
			return
		}
		if raw, has := obj["enum"]; has {
			vals, ok := raw.([]any)
			if !ok || len(vals) == 0 {
				t.Errorf("%s.enum must be a non-empty array, got %#v", path, raw)
			}
			for _, v := range vals {
				if s, ok := v.(string); ok && s == "" {
					t.Errorf(`%s.enum contains an empty string ""`, path)
				}
			}
		}
		for k, v := range obj {
			switch k {
			case "enum":
				continue
			case "properties", "$defs", "definitions", "patternProperties":
				if m, ok := v.(map[string]any); ok {
					for ck, cv := range m {
						walk(cv, path+"."+k+"."+ck)
					}
				}
			default:
				switch x := v.(type) {
				case map[string]any:
					walk(x, path+"."+k)
				case []any:
					for _, item := range x {
						walk(item, path+"."+k+"[]")
					}
				}
			}
		}
	}
	for _, tl := range tools {
		if len(tl.InputSchema) == 0 {
			continue
		}
		var schema any
		if err := json.Unmarshal(tl.InputSchema, &schema); err != nil {
			t.Fatalf("%s: invalid input_schema: %v", tl.Name, err)
		}
		walk(schema, tl.Name)
	}
}
