package prompts

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"unicode"

	"github.com/shannon0321/jarvis/server/internal/jsonsubset"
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

func TestReviewSchemasRequireCompleteProbesAndPermitCacheReferencesOnlyWithAccept(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"task_review", "leader_task_review"} {
		schema, err := jsonsubset.Compile(Tool(name).InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			fields        string
			accept, valid bool
		}{
			{`,"policy":"cacheable","result":"pass","proof":"tested"`, false, true},
			{`,"policy":"fresh_required","result":"pass","proof":"observed"`, true, true},
			{`,"result":"pass","proof":"tested"`, false, false},
			{`,"policy":"cacheable","proof":"tested"`, false, false},
			{`,"policy":"cacheable","result":"pass"`, true, false},
			{"", false, false},
			{"", true, true},
		} {
			args := `{"todo_id":"todo_example","verification":[{"criterion":1,"subject_fingerprint":"build"` + tc.fields + `}]`
			if tc.accept {
				args += `,"accept":{}`
			}
			value, err := jsonsubset.Decode([]byte(args + "}"))
			if err != nil {
				t.Fatal(err)
			}
			if problem := jsonsubset.Validate(schema, value); (problem == "") != tc.valid {
				t.Errorf("%s: %v got %q", name, tc, problem)
			}
		}
	}
}

func TestPlanReceiptSharesOnlyIdenticalRulesAcrossCatalogs(t *testing.T) {
	t.Parallel()
	shared := RenderRulesReceipt(RulesReceipt{Names: strings.Fields(strings.Repeat("release-check review-evidence ", 7)), Scope: "global"})
	batch := PlanReceipt{Plan: "example", Tasks: []PlanReceiptTask{
		{Title: "Build", TodoID: "build", Rules: shared, Catalog: []string{"build-guide"}},
		{Title: "Docs", TodoID: "docs", Rules: "docs-only"},
		{Title: "Check", TodoID: "check", Rules: shared, Catalog: []string{"test-guide"}},
		{Title: "Failed", Error: "unavailable", Rules: "not sent"},
	}}
	out := RenderPlanReceipt(batch)
	if strings.Count(out, shared) != 1 || !strings.Contains(out, "For build, check, "+shared) || !strings.Contains(out, "For docs, docs-only") || strings.Contains(out, "not sent") {
		t.Fatal(out)
	}
	for _, row := range []struct{ title, page string }{{"Build", "build-guide"}, {"Check", "test-guide"}} {
		_, rest, _ := strings.Cut(out, "- "+row.title)
		line, _, _ := strings.Cut(rest, "\n")
		if !strings.Contains(line, row.page) {
			t.Fatal(out)
		}
	}
}
