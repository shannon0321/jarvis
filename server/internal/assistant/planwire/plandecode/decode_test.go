package plandecode

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/planwire"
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
		"resources":[{"key":"test-output","mode":"shared"}],"on_done":"wake","attachments":[1,2]}]}`)
	tasks, err := decode(raw)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("%v %v", tasks, err)
	}
	got := tasks[0]
	if got.MachinePolicy != "flexible" || !got.Supervisor || got.Role != "worker" || got.TodoID != "todo_1" || len(got.Attachments) != 2 || got.OnDone != "wake" || len(got.Resources) != 1 || got.Resources[0].Key != "test-output" || got.Resources[0].Mode != "shared" {
		t.Fatalf("task = %+v", got)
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
	if tasks[0].Supervisor || tasks[1].Supervisor || !tasks[2].Supervisor {
		t.Fatalf("supervisors = %v %v %v", tasks[0].Supervisor, tasks[1].Supervisor, tasks[2].Supervisor)
	}
	if _, err := decode(json.RawMessage(`{"tasks":[{"title":"a","prompt":"p","machine":"box","supervisor":"none"}]}`)); err == nil {
		t.Fatal("accepted non-boolean supervisor")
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
}

func TestTaskPlanSchemaEnforcesPublishedBounds(t *testing.T) {
	t.Parallel()
	const prefix = `{"tasks":[{"title":"Review","prompt":"Inspect","machine":"box","cwd":"/work","done_when":["Report"]`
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
		{"machine policy", `,"machine_policy":"auto"`, "machine_policy"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			raw := prefix + tc.fields + "}]}"
			if tc.name == "empty plan" {
				raw = `{"tasks":[]}`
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
	// A criterion over the length limit is the assistant's to refuse (criteria.TooLong), not the published schema's.
	raw := json.RawMessage(`{"tasks":[{"title":"Review","prompt":"Inspect","machine":"box",
		"done_when":[" ", "", "` + strings.Repeat("界", 301) + `"],"resources":[{"key":"` + strings.Repeat("界", 171) + `","mode":"shared"}]}]}`)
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
