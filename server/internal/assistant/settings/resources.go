package settings

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	rq "github.com/shannon0321/jarvis/server/internal/resourcequeue"
)

// machines.resources: the shared resources registry (Machines › Resources, PUT /api/v1/resources), edited as a list of
// definitions instead of raw JSON: set replaces it, add appends one, remove drops one by id, each held to the registry's
// checks (rq.CheckDefinitions) before anything is saved.

const resourceSchema = `{"$defs":{"resource":{"type":"object","additionalProperties":false,"required":["id","capacity","mirror"],"properties":{` +
	`"id":{"type":"string","pattern":"^[A-Za-z0-9][A-Za-z0-9._/-]*$","description":"unique; no \"..\""},` +
	`"capacity":{"type":"integer","minimum":1,"maximum":64},` +
	`"mirror":{"type":"object","additionalProperties":false,"required":["machine","target"],"properties":{` +
	`"machine":{"type":"string","minLength":1,"description":"the computer (machine id) that reaches the runner"},` +
	`"target":{"type":"string","pattern":"^[^-\\s]\\S*$","description":"the runner's SSH destination"},` +
	`"port":{"type":"integer","minimum":0,"maximum":65535},` +
	`"identity":{"type":"string","description":"an SSH key file on that computer"}}},` +
	`"repositories":{"type":"object","additionalProperties":{"type":"string","minLength":1},"description":"project name: its repository"}}}},` +
	`"oneOf":[{"description":"set: the whole registry","type":"array","items":{"$ref":"#/$defs/resource"}},` +
	`{"description":"add: one resource","$ref":"#/$defs/resource"},{"description":"remove: a resource id","type":"string"}]}`

func (o Owned) resources() Entry {
	get := func(ctx context.Context) (string, error) {
		defs, err := o.Resources.Read(ctx)
		if err != nil {
			return "", err
		}
		raw, err := json.Marshal(nonNil(defs))
		return string(raw), err
	}
	meta := Meta{Applies: "once saved: the next refresh of the queues (within 15 seconds) reads the registry; leases already held stay",
		Preflight: "only these fields; unique ids of letters, digits and . _ / - without \"..\"; capacity 1 to 64; the mirror's machine " +
			"and an SSH target that is no option and has no spaces; a port up to 65535; repositories with names and places",
		Schema: json.RawMessage(resourceSchema),
		Raw: func(ctx context.Context) (json.RawMessage, error) {
			defs, err := o.Resources.Read(ctx)
			if err != nil {
				return nil, err
			}
			return json.Marshal(nonNil(defs))
		}}
	return ownedEntry("machines.resources", "assistant-settings_owned.title_machines_resources",
		"the shared resources registry (Machines › Resources): runners that several tasks queue for, each mirrored over SSH from "+
			"one computer. A resource is {id, capacity (jobs at once), mirror {machine, target, port?, identity?}, repositories?}",
		`set: the whole list [{"id", "capacity", "mirror": {"machine", "target", "port"?, "identity"?}, "repositories"?}] ([] clears it); `+
			`add: one resource; remove: its id`, []string{"get", "set", "add", "remove"}, meta, get,
		func(ctx context.Context, action string, raw json.RawMessage) (*Change, error) {
			defs, err := o.Resources.Read(ctx)
			if err != nil {
				return nil, err
			}
			defs = nonNil(defs)
			var next []rq.Definition
			var card func(i18n.Lang) string
			switch action {
			case "set":
				if err := strictJSON(raw, &next); err != nil {
					return nil, fmt.Errorf("set takes the whole list of resources ([] clears it): %v", err)
				} else if next == nil {
					return nil, errors.New("set takes the whole list of resources ([] clears it)")
				}
				card = func(l i18n.Lang) string {
					return i18n.T(l, "assistant-settings_owned.resources_set", i18n.Args{"before": resourceList(l, defs), "after": resourceList(l, next)})
				}
			case "add":
				var d rq.Definition
				if err := strictJSON(raw, &d); err != nil {
					return nil, fmt.Errorf("add takes one resource {id, capacity, mirror, repositories?}: %v", err)
				}
				if slices.ContainsFunc(defs, func(x rq.Definition) bool { return x.ID == d.ID }) {
					return nil, fmt.Errorf("a shared resource %q exists already (set replaces the list)", d.ID)
				}
				next = append(slices.Clone(defs), d)
				card = func(l i18n.Lang) string {
					return i18n.T(l, "assistant-settings_owned.resources_add", i18n.Args{"id": d.ID, "capacity": d.Capacity, "machine": d.Mirror.Machine})
				}
			case "remove":
				var id string
				if err := json.Unmarshal(raw, &id); err != nil {
					return nil, errors.New("remove takes a resource's id (get lists them)")
				}
				i := slices.IndexFunc(defs, func(x rq.Definition) bool { return x.ID == id })
				if i < 0 {
					return nil, fmt.Errorf("no shared resource %q (get lists them)", id)
				}
				next = slices.Delete(slices.Clone(defs), i, i+1)
				card = func(l i18n.Lang) string {
					return i18n.T(l, "assistant-settings_owned.resources_remove", i18n.Args{"id": id})
				}
			}
			if err := rq.CheckDefinitions(next); err != nil {
				return nil, err
			}
			before, _ := json.Marshal(defs)
			after, _ := json.Marshal(next)
			if bytes.Equal(before, after) {
				return &Change{Summary: "machines.resources is unchanged"}, nil
			}
			return &Change{Card: card, Apply: func(ctx context.Context) (string, error) {
				if err := o.Resources.Write(ctx, next); err != nil {
					return "", err
				}
				return fmt.Sprintf("Shared resources saved: %d (%s).", len(next), orNothing(resourceIDs(next))), nil
			}}, nil
		})
}

func nonNil(defs []rq.Definition) []rq.Definition {
	if defs == nil {
		return []rq.Definition{}
	}
	return defs
}

func resourceIDs(defs []rq.Definition) []string {
	ids := make([]string, 0, len(defs))
	for _, d := range defs {
		ids = append(ids, d.ID)
	}
	return ids
}

// resourceList is a registry as the card shows it, in l: each id with its capacity.
func resourceList(l i18n.Lang, defs []rq.Definition) string {
	shown := make([]string, 0, len(defs))
	for _, d := range defs {
		shown = append(shown, d.ID+" ×"+strconv.Itoa(d.Capacity))
	}
	return Clipped(l, strings.Join(shown, ", "))
}
