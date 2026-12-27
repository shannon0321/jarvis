// Package plandecode validates and decodes task_plan arguments against the published schema.
package plandecode

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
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
	root, err := jsonsubset.Compile(schema)
	if err != nil {
		return nil, nil, []error{err}
	}
	value, err := jsonsubset.Decode(args)
	if err != nil {
		return nil, nil, []error{proto.RefuseWork(proto.WorkErrorInvalidArguments, fmt.Errorf("arguments: %w", err))}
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
		return nil, nil, problems
	}
	if briefsOptional {
		itemSchema["required"] = []any{"title", "prompt", "machine"}
	}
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
		role, hasRole := fields["role"]
		delete(fields, "role")
		workers, hasWorkers := fields["workers"] // no longer offered: several Agents are several subtasks of one request
		delete(fields, "workers")
		policy, hasPolicy := fields["machine_policy"] // no longer offered: old calls still set it
		delete(fields, "machine_policy")
		if value, given := fields["part_of"]; given {
			delete(fields, "part_of")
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
		contextRequest, contextErr := takeContextPolicy(fields)
		if contextErr != nil {
			problems = append(problems, fmt.Errorf("%s: %w", at, contextErr))
		}
		for problem := range jsonsubset.Violations(itemSchema, raw, at) {
			problems = append(problems, schemaProblem(problem))
		}
		if hasRole {
			fields["role"] = role
			if _, ok := role.(string); !ok {
				problems = append(problems, proto.RefuseWork(proto.WorkErrorInvalidArguments, fmt.Errorf("%s: role should be a string", at)))
			}
		}
		var workerPolicies []*proto.ContextPolicy
		if hasWorkers {
			if list, ok := workers.([]any); ok {
				workerPolicies = make([]*proto.ContextPolicy, len(list))
				for j, rawWorker := range list {
					field, _ := rawWorker.(map[string]any)
					workerPolicy, err := takeContextPolicy(field)
					if err != nil {
						problems = append(problems, fmt.Errorf("%s worker %d: %w", at, j+1, err))
					}
					workerPolicies[j] = workerPolicy
				}
			}
			fields["workers"] = workers
		}
		if hasPolicy {
			fields["machine_policy"] = policy
		}
		// JSON Schema integers include values spelled 1.0 or 1e0.
		if attachments, ok := fields["attachments"].([]any); ok {
			for j, value := range attachments {
				if n, ok := value.(json.Number); ok {
					if f, err := n.Float64(); err == nil && f == math.Trunc(f) && f > 0 && f < float64(math.MaxInt) {
						attachments[j] = int(f)
					}
				}
			}
		}
		data, _ := json.Marshal(raw)
		err := json.Unmarshal(data, &tasks[i])
		tasks[i].ContextPolicy = contextRequest
		for j, workerPolicy := range workerPolicies {
			if j < len(tasks[i].Workers) {
				tasks[i].Workers[j].ContextPolicy = workerPolicy
			}
		}
		if err != nil && len(problems) == before {
			problems = append(problems, proto.RefuseWork(proto.WorkErrorInvalidArguments, fmt.Errorf("%s: %w", at, err)))
		}
	}
	maxItems, _ := taskList["maxItems"].(json.Number).Int64()
	if int64(len(tasks)) > maxItems {
		return nil, nil, problems
	}
	return tasks, parent, problems
}

func takeContextPolicy(fields map[string]any) (*proto.ContextPolicy, error) {
	value, exists := fields["context_policy"]
	if !exists {
		return nil, nil
	}
	delete(fields, "context_policy")
	raw, _ := json.Marshal(value)
	return contextpolicy.Decode(raw)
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
