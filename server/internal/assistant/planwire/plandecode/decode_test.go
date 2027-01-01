package plandecode

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/planwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func decode(args json.RawMessage) ([]planwire.Task, error) {
	tasks, _, problems := Decode(args, prompts.Tool("task_plan").InputSchema, true)
	return tasks, planwire.Rejected(problems)
}

func TestDecodeReadsTaskFieldsIncludingResources(t *testing.T) {
	t.Parallel()
	raw := json.RawMessage(`{"tasks":[{"title":"t","prompt":"p","machine":"box","machine_policy":"flexible","cwd":"/code","supervisor":true,"done_when":["a"],
		"role":"worker","tier":"complex","model":"m","effort":"high","todo_id":"todo_1","part_of":"todo_0","after":["todo_2"],
		"resources":[{"key":"test-output","mode":"shared"}],"on_done":"wake","attachments":[1.0,2e0]}]}`)
	tasks, err := decode(raw)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("%v %v", tasks, err)
	}
	got := tasks[0]
	if got.MachinePolicy != "flexible" || got.Supervisor == nil || !*got.Supervisor || got.Role != "worker" || got.TodoID != "todo_1" || !slices.Equal(got.Attachments, []int{1, 2}) || got.OnDone != "wake" || len(got.Resources) != 1 || got.Resources[0].Key != "test-output" || got.Resources[0].Mode != "shared" {
		t.Fatalf("task = %+v", got)
	}
}

func TestDecodeReportsTaskAndWorkerPolicyRefusalsIndependently(t *testing.T) {
	t.Parallel()
	raw := json.RawMessage(`{"tasks":[{
		"context_policy":{"auto_compact_token":200},"title":"t","prompt":"p","machine":"box",
		"workers":[{"title":"a","context_policy":{"auto_compact_tokens":0}},{"title":"b","context_policy":{"context_window_tokens":400}}]
	}]}`)
	tasks, _, problems := Decode(raw, prompts.Tool("task_plan").InputSchema, true)
	if len(problems) != 2 {
		t.Fatalf("problems = %v", problems)
	}
	for i, want := range []struct{ code, path, field string }{
		{contextpolicy.Unsupported, "task 1/context_policy", "auto_compact_token"},
		{contextpolicy.OutOfRange, "task 1/workers/0/context_policy", "auto_compact_tokens"},
	} {
		code, details := contextpolicy.ErrorDetails(problems[i])
		var got struct{ Field string }
		if err := json.Unmarshal(details, &got); err != nil || code != want.code || got.Field != want.field ||
			!strings.Contains(problems[i].Error(), want.path) {
			t.Errorf("problem = %v, code = %q, details = %s", problems[i], code, details)
		}
	}
	window := 400
	if len(tasks) != 1 || tasks[0].Title != "t" || len(tasks[0].Workers) != 2 ||
		!tasks[0].Workers[1].ContextPolicy.Equal(&proto.ContextPolicy{ContextWindowTokens: &window}) {
		t.Fatalf("decodable fields were lost: %+v", tasks)
	}
}

func TestDecodeTopicGroup(t *testing.T) {
	schema := prompts.Tool("task_plan").InputSchema
	tasks := `,"tasks":[{"title":"Demo","prompt":"Run the demo","machine":"box"}]}`
	_, parent, errs := Decode(json.RawMessage(`{"part_of":" todo_root ","group":" Visual polish "`+tasks), schema, true)
	if len(errs) != 0 || parent == nil || parent.Ref != "todo_root" || parent.Group != "Visual polish" || parent.Legacy {
		t.Fatalf("parent = %+v, errors = %v", parent, errs)
	}
	for _, field := range []string{`"group":"   "`, `"group":1`, `"group":"` + strings.Repeat("a", 257) + `"`} {
		if _, _, errs := Decode(json.RawMessage("{"+field+tasks), schema, true); len(errs) == 0 {
			t.Errorf("accepted invalid %s", field)
		}
	}
}

// Each schema problem carries its refusal code: over a length or a count is too long, any other an invalid argument.
func TestDecodeCodesSchemaProblems(t *testing.T) {
	t.Parallel()
	for args, want := range map[string]string{
		`{"tasks":[{"title":"` + strings.Repeat("t", 4097) + `","prompt":"p","machine":"box"}]}`: proto.WorkErrorTooLong,
		`{"tasks":[{"title":"t","machine":"box"}]}`:                                              proto.WorkErrorInvalidArguments,
		`{"tasks":[{"title":"t","prompt":"p","machine":"box","colour":"red"}]}`:                  proto.WorkErrorInvalidArguments,
		`{"tasks":`: proto.WorkErrorInvalidArguments,
	} {
		if _, err := decode(json.RawMessage(args)); proto.WorkRefusalCode(err) != want {
			t.Errorf("%.60s: %v, want code %q", args, err, want)
		}
	}
}

func TestDecodeReadsTheSupervisorAsAPlainBoolean(t *testing.T) {
	t.Parallel()
	tasks, err := decode(json.RawMessage(`{"tasks":[{"title":"a","prompt":"p","machine":"box"},{"title":"b","prompt":"p","machine":"box","supervisor":false},{"title":"c","prompt":"p","machine":"box","supervisor":true}]}`))
	if err != nil || len(tasks) != 3 {
		t.Fatalf("%v %v", tasks, err)
	}
	if tasks[0].Supervisor != nil || tasks[1].Supervisor == nil || *tasks[1].Supervisor || tasks[2].Supervisor == nil || !*tasks[2].Supervisor {
		t.Fatalf("supervisors = %v %v %v", tasks[0].Supervisor, tasks[1].Supervisor, tasks[2].Supervisor)
	}
	if _, err := decode(json.RawMessage(`{"tasks":[{"title":"a","prompt":"p","machine":"box","supervisor":"none"}]}`)); err == nil {
		t.Fatal("accepted non-boolean supervisor")
	}
}

func TestDecodeSupervisorAppliesToTheWholeBatch(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"true", "false", "null", "1"} {
		tasks, err := decode(json.RawMessage(`{"supervisor":` + value + `,"tasks":[{"title":"a","prompt":"p","machine":"box"},{"title":"b","prompt":"p","machine":"box","supervisor":true}]}`))
		if value == "null" || value == "1" {
			if err == nil {
				t.Fatalf("accepted supervisor=%s", value)
			}
			continue
		}
		if err != nil || len(tasks) != 2 {
			t.Fatalf("batch: %v %v", tasks, err)
		}
		for _, task := range tasks {
			if task.Supervisor == nil || *task.Supervisor != (value == "true") {
				t.Fatalf("supervisor=%s: %+v", value, task)
			}
		}
	}
}

func TestDecodeRefusesAFieldOutsideTheContractByNameAndTaskNumber(t *testing.T) {
	t.Parallel()
	for _, field := range []string{"goal", "context", "why", "user_requested", "permission", "launcher", "speed", "ultracode",
		"workspace", "host", "expect_minutes", "checks", "project", "inbox_item", "continues", "continues_why",
		"scope_revision", "started_why", "join", "check_in", "out_of_bounds", "titel"} {
		raw := json.RawMessage(`{"tasks":[{"title":"a","prompt":"p","machine":"box"},{"title":"b","prompt":"p","machine":"box","` + field + `":"x"}]}`)
		_, err := decode(raw)
		if err == nil || !strings.Contains(err.Error(), `"`+field+`"`) || !strings.Contains(err.Error(), "task 2") {
			t.Errorf("%s: %v", field, err)
		}
	}
	if _, err := decode(json.RawMessage(`{"tasks":[{"title":"a","prompt":"p","machine":"box"}],"plan":1}`)); err == nil || !strings.Contains(err.Error(), `"plan"`) {
		t.Errorf("a field of the call: %v", err)
	}
	if _, err := decode(json.RawMessage(`{"tasks":[{"title":"a","prompt":"p","machine":"box","workers":[{"context_polciy":{}}]}]}`)); proto.WorkRefusalCode(err) != proto.WorkErrorInvalidArguments || !strings.Contains(err.Error(), `"context_polciy"`) {
		t.Errorf("a field of a legacy worker: %v", err)
	}
}

func TestTaskPlanSchemaEnforcesPublishedBounds(t *testing.T) {
	t.Parallel()
	const prefix = `{"tasks":[{"prompt":"Inspect","machine":"box","cwd":"/work"`
	for _, tc := range []struct {
		name, fields, want string
	}{
		{"empty plan", "", "at least 1 items"},
		{"title", `,"title":"` + strings.Repeat("界", 4097) + `"`, "title: should be at most 4096"},
		{"criteria count", `,"done_when":["1","2","3","4","5","6","7"]`, "done_when: should have at most 6"},
		{"after", `,"after":["#01"]`, "after[1]"},
		{"parent", `,"part_of":"#1"`, "part_of"},
		{"relations", `,"related_to":["foobar"]`, "related_to[1]"},
		{"model", `,"model":"-invalid"`, "model"},
		{"attachments", `,"attachments":[0]`, "attachments[1]: should be at least 1"},
		{"resource key", `,"resources":[{"key":"` + strings.Repeat("a", 513) + `","mode":"shared"}]`, "resources[1].key: should be at most 512"},
		{"resource mode", `,"resources":[{"key":"build","mode":"unsafe"}]`, "resources[1].mode"},
		{"on done", `,"on_done":"ping"`, "on_done"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var raw string
			switch tc.name {
			case "empty plan":
				raw = `{"tasks":[]}`
			case "title":
				raw = prefix + tc.fields + "}]}"
			default:
				raw = prefix + `,"title":"Review"` + tc.fields + "}]}"
			}
			_, err := decode(json.RawMessage(raw))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("wanted %q: %v", tc.want, err)
			}
		})
	}
}

func TestTaskPlanSchemaLeavesContextualChecksToAssistant(t *testing.T) {
	t.Parallel()
	schema := prompts.Tool("task_plan").InputSchema
	for _, key := range []string{`"contains"`, `"x-maxUtf8Bytes"`, `"items": {"type": "string", "maxLength": 300}`} {
		if strings.Contains(string(schema), key) {
			t.Errorf("task_plan publishes %s", key)
		}
	}
	// A criterion may contain multiple sentences and exceed the display width.
	raw := json.RawMessage(`{"tasks":[{"title":"Review","prompt":"Inspect","machine":"box",
		"done_when":["` + strings.Repeat("界", 4097) + `"],"resources":[{"key":"` + strings.Repeat("界", 171) + `","mode":"shared"}]}]}`)
	if _, _, problems := Decode(raw, schema, false); len(problems) != 0 {
		t.Fatalf("schema rejected fields reserved for contextual validation: %v", problems)
	}
}

// The title's bound is against oversized input, not a display width: a 41-character title passes, 4097 do not.
func TestTaskPlanTitleBoundCountsUnicodeCodePointsAndLeavesCriteriaToTheAssistant(t *testing.T) {
	t.Parallel()
	for _, size := range []int{41, 4096, 4097} {
		for _, n := range []int{301, 4097} {
			raw, err := json.Marshal(map[string]any{"tasks": []any{map[string]any{"title": strings.Repeat("界", size), "prompt": "Check", "machine": "box", "done_when": []string{strings.Repeat("é", n), "b", "c", "d", "e", "f"}}}})
			if err != nil {
				t.Fatal(err)
			}
			_, err = decode(raw)
			if (err != nil) != (size > 4096) {
				t.Errorf("title=%d criterion=%d: %v", size, n, err)
			}
		}
	}
}

func TestDecodePlanParent(t *testing.T) {
	const task = `"title":"Build","prompt":"Compile","machine":"box"`
	for _, tc := range []struct {
		name, raw, want string
		legacy, refused bool
	}{
		{"title", `{"part_of":"  Example release  ","tasks":[{` + task + `}]}`, "Example release", false, false},
		{"legacy ID", `{"tasks":[{` + task + `,"part_of":"todo_a"}]}`, "todo_a", true, false},
		{"matching ID", `{"part_of":"todo_a","tasks":[{` + task + `,"part_of":"todo_a"}]}`, "todo_a", false, false},
		{"standalone", `{"part_of":"","tasks":[{` + task + `}]}`, "", false, false},
		{"conflict", `{"part_of":"todo_a","tasks":[{` + task + `,"part_of":"todo_b"}]}`, "", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, parent, problems := Decode(json.RawMessage(tc.raw), prompts.Tool("task_plan").InputSchema, true)
			if tc.refused {
				if err := planwire.Rejected(problems); proto.WorkRefusalCode(err) != proto.WorkErrorInvalidArguments {
					t.Fatalf("expected conflicting parent refusal: %v", err)
				}
			} else if len(problems) != 0 || parent == nil || *parent != (planwire.Parent{Ref: tc.want, Legacy: tc.legacy}) {
				t.Fatalf("expected parent %q (legacy=%t), got %+v (%v)", tc.want, tc.legacy, parent, problems)
			}
		})
	}
}

func TestRoomTaskBindingIsBatchScoped(t *testing.T) {
	t.Parallel()
	const id = "line_000000000000000000000001"
	raw := json.RawMessage(`{"room_id":"room_x","room_task_id":"` + id + `","tasks":[{"title":"Local","public_title":"Review","prompt":"Inspect","machine":"box"}]}`)
	tasks, parent, room, problems := DecodeBatch(raw, prompts.Tool("task_plan").InputSchema, true)
	if len(problems) != 0 || len(tasks) != 1 || room.ID != "room_x" || room.TaskID != id || parent != nil || tasks[0].PartOf != "" || tasks[0].Agent != "" {
		t.Fatalf("batch: %+v %+v %v", room, tasks, problems)
	}
	if _, err := decode(raw); err == nil {
		t.Fatal("private supervisor accepted a public binding")
	}
	bad := json.RawMessage(`{"tasks":[{"title":"Local","room_task_id":"` + id + `","prompt":"Inspect","machine":"box"}]}`)
	if _, _, _, problems := DecodeBatch(bad, prompts.Tool("task_plan").InputSchema, true); len(problems) == 0 {
		t.Fatal("per-item binding accepted")
	}
}
