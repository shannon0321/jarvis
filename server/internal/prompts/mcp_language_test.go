package prompts

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"unicode"
)

func TestMCPToolsUseEnglishInstructions(t *testing.T) {
	for name := range mcpTools() {
		tool := Tool(name)
		for _, body := range []string{tool.Description, string(tool.InputSchema)} {
			if strings.Contains(body, "Simplified Chinese") || strings.ContainsFunc(body, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
				t.Errorf("%s contains locale-specific instructions", name)
			}
		}
	}
}

func TestMCPToolSchemaIsAnIndependentCopy(t *testing.T) {
	tool := Tool("task_plan")
	tool.InputSchema[0] = 'X'
	if Tool("task_plan").InputSchema[0] != '{' {
		t.Fatal("caller mutated cached schema")
	}
}

// A criterion's length limit is the server's to refuse, with a hint, in the schema; task_review's
// verification names a criterion by number as accept.evidence does, and leaves verified_at and ttl optional.
func TestCriterionSchemasLeaveTheLengthToTheServerAndTakeNumbers(t *testing.T) {
	for name, path := range map[string][]string{
		"task_plan":   {"properties", "tasks", "items", "properties", "done_when", "items"},
		"agent_send":  {"properties", "task", "properties", "done_when", "items"},
		"todo_update": {"properties", "done_when", "items"},
	} {
		var schema any
		if err := json.Unmarshal(Tool(name).InputSchema, &schema); err != nil {
			t.Fatal(err)
		}
		for _, key := range path {
			schema = schema.(map[string]any)[key]
		}
		if item := schema.(map[string]any); item["type"] != "string" || item["maxLength"] != nil {
			t.Errorf("%s criterion schema = %v", name, item)
		}
	}
	var review struct {
		Properties struct {
			Verification struct {
				Items struct {
					Required   []string                  `json:"required"`
					Properties map[string]map[string]any `json:"properties"`
				} `json:"items"`
			} `json:"verification"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(Tool("task_review").InputSchema, &review); err != nil {
		t.Fatal(err)
	}
	item := review.Properties.Verification.Items
	if !reflect.DeepEqual(item.Required, []string{"subject_fingerprint"}) || item.Properties["criterion"]["type"] != "integer" ||
		item.Properties["criterion_id"] == nil {
		t.Errorf("task_review verification item = %+v", item)
	}
}
