package interruptbatch

import (
	"cmp"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"reflect"
	"slices"
	"strings"
	"time"
)

// Receipt decodes only the fields used by interruption batches. Other fields,
// including nested details written by a different version, travel unchanged.
type Receipt struct {
	Cut
	State string         `json:"state"`
	Error string         `json:"error,omitempty"`
	Group string         `json:"group,omitempty"`
	Batch *Batch         `json:"batch,omitempty"`
	Other jsontext.Value `json:",embed"`
}

// Read recognizes an interrupted receipt without taking ownership of the stored body.
func Read(raw json.RawMessage) (Receipt, bool) {
	var r Receipt
	ok := jsonv2.Unmarshal(raw, &r, json.DefaultOptionsV1()) == nil && r.State == "interrupted"
	return r, ok
}

// Feed accumulates receipts once across the requested page and its surrounding pages.
type Feed struct {
	Cuts  []Receipt
	later map[string]time.Time
}

// Add also records subsequent activity on the task, even when it was not interrupted.
func (f *Feed) Add(id, todo string, at time.Time, raw json.RawMessage) {
	if f.later == nil {
		f.later = make(map[string]time.Time)
	}
	if todo != "" && at.After(f.later[todo]) {
		f.later[todo] = at
	}
	if r, ok := Read(raw); ok {
		r.Receipt, r.TodoID, r.At = id, todo, at
		f.Cuts = append(f.Cuts, r)
	}
}

// Project returns only changed bodies. Absent entries keep the original bytes,
// so a first refresh does not publish an unchanged receipt.
func (f *Feed) Project(resolve func(Cut, bool) string, cause func(string) string) map[string]json.RawMessage {
	slices.SortFunc(f.Cuts, func(a, b Receipt) int {
		if c := a.At.Compare(b.At); c != 0 {
			return c
		}
		return strings.Compare(a.Receipt, b.Receipt)
	})
	groups := make(map[string][]Cut)
	byID := make(map[string]Receipt, len(f.Cuts))
	for _, r := range f.Cuts {
		byID[r.Receipt] = r
		c := r.Cut
		if c.Cause == "" {
			c.Cause = cause(r.Error)
		}
		c.Resolution = resolve(c, f.later[c.TodoID].After(c.At))
		head := cmp.Or(r.Group, c.Receipt)
		groups[head] = append(groups[head], c)
	}
	out := make(map[string]json.RawMessage)
	for head, group := range groups {
		var batch *Batch
		if len(group) > 1 && Distinct(group) > 1 {
			b := Of(group)
			batch = &b
		}
		for _, c := range group {
			before := byID[c.Receipt]
			r := before
			r.Cut, r.Batch = c, nil
			if batch == nil {
				r.Group = ""
			} else if c.Receipt == head {
				r.Batch = batch
			}
			if r.Cut == before.Cut && r.Group == before.Group && reflect.DeepEqual(r.Batch, before.Batch) {
				continue
			}
			if raw, err := jsonv2.Marshal(r, json.DefaultOptionsV1()); err == nil {
				out[c.Receipt] = raw
			}
		}
	}
	return out
}
