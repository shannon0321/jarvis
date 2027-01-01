// Package plandecode validates and decodes task_plan arguments against the published schema.
package plandecode

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"

	"github.com/shannon0321/jarvis/server/internal/assistant/planwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/jsonsubset"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Decode uses the published schema to check every argument before it is used.
// It returns decodable fields too, so the caller can report contextual errors in
// the same reply. Legacy fields are accepted separately from the public schema.
func Decode(args, schema json.RawMessage, briefsOptional bool) ([]planwire.Task, *planwire.Parent, []error) {
	tasks, parent, room, problems := DecodeBatch(args, schema, briefsOptional)
	if room.TaskID != "" {
		problems = append(problems, proto.RefuseWork(proto.WorkErrorInvalidArguments, errors.New("room_task_id requires Main or the room conversation")))
	}
	return tasks, parent, problems
}

// DecodeBatch decodes the public destination only for callers that can plan for rooms.
func DecodeBatch(args, schema json.RawMessage, briefsOptional bool) ([]planwire.Task, *planwire.Parent, planwire.Room, []error) {
	var room planwire.Room
	root, err := jsonsubset.Compile(schema)
	if err != nil {
		return nil, nil, room, []error{err}
	}
	value, err := jsonsubset.Decode(args)
	if err != nil {
		return nil, nil, room, []error{proto.RefuseWork(proto.WorkErrorInvalidArguments, fmt.Errorf("arguments: %w", err))}
	}
	top, isObject := value.(map[string]any)
	properties := root["properties"].(map[string]any)
	taskList := properties["tasks"].(map[string]any)
	itemSchema := taskList["items"].(map[string]any)
	delete(taskList, "items") // Check the envelope separately to name tasks by slot.
	var problems []error
	for problem := range jsonsubset.Violations(root, value, "arguments") {
		problems = append(problems, schemaProblem(problem))
	}
	wire, _ := top["tasks"].([]any)
	if !isObject || len(wire) == 0 {
		return nil, nil, room, problems
	}
	var input struct {
		Tasks []json.RawMessage `json:"tasks"`
	}
	if err := jsonv2.Unmarshal(args, &input); err != nil {
		return nil, nil, room, append(problems, proto.RefuseWork(proto.WorkErrorInvalidArguments, fmt.Errorf("arguments: %w", err)))
	}
	if briefsOptional {
		itemSchema["required"] = []any{"title", "prompt", "machine"}
	}
	itemProperties := itemSchema["properties"].(map[string]any)
	// Legacy fields are read even though they are no longer advertised.
	for _, field := range []string{"workers", "machine_policy", "part_of"} {
		itemProperties[field] = map[string]any{}
	}
	itemProperties["supervisor"] = properties["supervisor"]
	itemProperties["effects"] = map[string]any{}
	itemProperties["phase"] = map[string]any{}
	itemProperties["role"] = map[string]any{"type": "string"}
	// Policy validation supplies a context-specific refusal for both tasks and workers.
	itemProperties["context_policy"] = map[string]any{}
	room.ID, _ = top["room_id"].(string)
	room.TaskID, _ = top["room_task_id"].(string)
	var parent *planwire.Parent
	ref, hasRef := top["part_of"].(string)
	group, hasGroup := top["group"].(string)
	if hasRef || hasGroup {
		parent = &planwire.Parent{Ref: strings.TrimSpace(ref), Group: strings.TrimSpace(group)}
	}
	tasks := make([]planwire.Task, len(wire))
	for i, raw := range wire {
		at := fmt.Sprintf("task %d", i+1)
		before := len(problems)
		fields, _ := raw.(map[string]any)
		if value, given := fields["part_of"]; given {
			if v, ok := value.(string); ok {
				v = strings.TrimSpace(v)
				if v != "" && (!strings.HasPrefix(v, "todo_") || len(v) == len("todo_") || strings.IndexFunc(v, unicode.IsSpace) >= 0) {
					problems = append(problems, proto.RefuseWork(proto.WorkErrorInvalidArguments, fmt.Errorf("%s: legacy part_of requires a todo_ ID", at)))
				} else if parent == nil {
					parent = &planwire.Parent{Ref: v, Legacy: true}
				} else if v != parent.Ref {
					problems = append(problems, proto.RefuseWork(proto.WorkErrorInvalidArguments, fmt.Errorf("%s: part_of must agree with the plan's part_of", at)))
				}
			} else {
				problems = append(problems, proto.RefuseWork(proto.WorkErrorInvalidArguments, fmt.Errorf("%s: part_of should be a string", at)))
			}
		}
		for problem := range jsonsubset.Violations(itemSchema, raw, at) {
			problems = append(problems, schemaProblem(problem))
		}
		schemaOK := len(problems) == before
		readPolicy := jsonv2.UnmarshalFromFunc(func(dec *jsontext.Decoder, policy **proto.ContextPolicy) error {
			value, err := dec.ReadValue()
			if err != nil {
				return err
			}
			*policy, err = contextpolicy.Decode(value)
			if err != nil {
				problems = append(problems, fmt.Errorf("%s%s: %w", at, dec.StackPointer(), err))
			}
			return nil
		})
		err := jsonv2.Unmarshal(input.Tasks[i], &tasks[i], jsonv2.RejectUnknownMembers(true),
			json.ReportErrorsWithLegacySemantics(true), // Keep decoding fields for contextual validation.
			jsonv2.WithUnmarshalers(jsonv2.JoinUnmarshalers(readPolicy, jsonv2.UnmarshalFunc(attachmentIndex))))
		if choice, ok := top["supervisor"].(bool); ok {
			tasks[i].Supervisor = &choice
		}
		tasks[i].PartOf = "" // The legacy value was consumed as the plan's parent.
		if err != nil && schemaOK {
			problems = append(problems, proto.RefuseWork(proto.WorkErrorInvalidArguments, fmt.Errorf("%s: %w", at, err)))
		}
	}
	maxItems, _ := taskList["maxItems"].(json.Number).Int64()
	if int64(len(tasks)) > maxItems {
		return nil, nil, room, problems
	}
	return tasks, parent, room, problems
}

// JSON Schema integers include values spelled 1.0 or 1e0.
func attachmentIndex(raw []byte, index *int) error {
	err := json.Unmarshal(raw, index)
	if err == nil {
		return nil
	}
	if f, parseErr := strconv.ParseFloat(string(raw), 64); parseErr == nil && f == math.Trunc(f) && f > 0 && f < float64(math.MaxInt) {
		*index = int(f)
		return nil
	}
	return err
}

// schemaProblem is a schema violation with its refusal code: over a length or a count is too long, any other is an
// invalid argument.
func schemaProblem(v jsonsubset.Violation) error {
	code := proto.WorkErrorInvalidArguments
	if v.Keyword == "maxLength" || v.Keyword == "maxItems" {
		code = proto.WorkErrorTooLong
	}
	return proto.RefuseWork(code, errors.New(v.Text))
}
