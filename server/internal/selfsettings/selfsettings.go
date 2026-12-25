// Package selfsettings is what the hub and the extension manager share of persona_settings: an entry, a change and how an
// action becomes one. It also builds some of the hub's entries from small dependencies: the table of plain values (the
// update channel and auto-update) and a computer's name and manager (machines.go).
package selfsettings

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// What describe says a change does (as the assistant's settings domain names them).
const (
	RiskNormal    = "normal"    // applies at once and answers with before → after
	RiskSensitive = "sensitive" // waits for the owner's decision on a card
)

// Setting is one entry: what it is, how to read it and how a change is made. A value has Set; a list has Add and Remove.
type Setting struct {
	Key, Title, About string
	Value             string // what Set and Add take as value, for the model
	Now               string // what a list shows in place of Get's answer (an extension's: its switch)
	// Risk and Applies are what describe says of a change (empty: the side's default); Schema is the value's JSON Schema.
	Risk, Applies string
	Schema        json.RawMessage
	Get           func(context.Context) (string, error)
	Set           func(context.Context, json.RawMessage) (*Change, error)
	Add           func(context.Context, json.RawMessage) (*Change, error)
	Remove        func(ctx context.Context, id string) (*Change, error)
}

// Change is what an action would do: Summary says it, Apply makes it (nil: nothing to change). With neither Fields nor
// Confirm it is made at once.
type Change struct {
	Summary string        // what the owner's card shows, in the owner's language
	Told    string        // the same in English for the model, where the setting's own value does not say it
	Fields  []proto.Field // what the owner types on a card, a password among them: it never passes through the model
	Confirm bool          // a card without fields: the owner decides on the change itself
	Apply   func(ctx context.Context, values map[string]string) (string, error)
}

// Call is one persona_settings action.
type Call struct {
	Action string          `json:"action"`
	Key    string          `json:"key"`
	Value  json.RawMessage `json:"value"`
	ID     string          `json:"id"`
}

// Find is the entry of key.
func Find(all []Setting, key string) (Setting, bool) {
	i := slices.IndexFunc(all, func(s Setting) bool { return s.Key == key })
	if i < 0 {
		return Setting{}, false
	}
	return all[i], true
}

// Actions are what s takes.
func (s Setting) Actions() []string {
	a := []string{"get"}
	if s.Set != nil {
		a = append(a, "set")
	}
	if s.Add != nil {
		a = append(a, "add")
	}
	if s.Remove != nil {
		a = append(a, "remove")
	}
	return a
}

// Current is the value in effect as a list shows it: one clipped line, "" when it cannot be read.
func (s Setting) Current(ctx context.Context) string {
	if s.Get == nil || s.Now != "" {
		return s.Now
	}
	v, err := s.Get(ctx)
	if err != nil {
		return ""
	}
	v = strings.Join(strings.Fields(v), " ")
	if r := []rune(v); len(r) > 160 {
		v = string(r[:160]) + "…"
	}
	return v
}

// Propose is the change c asks of s, built from the state as it is now.
func (s Setting) Propose(ctx context.Context, c Call) (*Change, error) {
	switch {
	case c.Action == "set" && s.Set != nil:
		return s.Set(ctx, c.Value)
	case c.Action == "add" && s.Add != nil:
		return s.Add(ctx, c.Value)
	case c.Action == "remove" && s.Remove != nil:
		return s.Remove(ctx, c.ID)
	}
	return nil, fmt.Errorf("%s does not take %q (it takes %s)", s.Key, c.Action, strings.Join(s.Actions(), ", "))
}

// Approve makes the change c the owner allowed on a card that showed summary. It is built again from the current state:
// one that reads otherwise by now is stale and nothing is made of it.
func (s Setting) Approve(ctx context.Context, c Call, summary string, values map[string]string) (string, error) {
	fresh, err := s.Propose(ctx, c)
	if err != nil {
		return "", err
	}
	if fresh == nil || fresh.Apply == nil || fresh.Summary != summary {
		return "", fmt.Errorf("%s changed since the card was shown; nothing saved: get it again (%w)", s.Key, approval.ErrStale)
	}
	for _, f := range fresh.Fields {
		if !f.Optional && strings.TrimSpace(values[f.Key]) == "" {
			return "", fmt.Errorf("%s was left empty in the web app: nothing changed", f.Label)
		}
	}
	return fresh.Apply(ctx, values)
}

// Unchanged is what a change that would change nothing answers the model. A Change's summary is worded for the owner's
// card, in the owner's language; the model is told in English and by key.
func (s Setting) Unchanged() string { return s.Key + " already has that value: nothing changed." }

// Saved is what change, applied at once, answers the model: what it changed (Told, else the value before and now), then
// what applying it said.
func (s Setting) Saved(ctx context.Context, before string, change *Change, applied string) string {
	line := change.Told
	if line == "" {
		line = s.Key + " is saved."
		if now := s.Current(ctx); now != before {
			line = s.Key + ": " + OrNone(before) + " → " + OrNone(now)
		}
	}
	return strings.TrimSpace(line + "\n" + applied)
}

// OrNone is a value as the model reads it.
func OrNone(s string) string {
	if strings.TrimSpace(s) == "" {
		return "(none)"
	}
	return s
}

// Value is one plain setting: a boolean, or one of a few words (Enum).
type Value struct {
	Key, About string
	Enum       []string
	Get        func(context.Context) (string, error)
	Put        func(context.Context, string) error
}

func tableText(l i18n.Lang, name string, args ...i18n.Args) string {
	return i18n.T(l, "hub-self_settings_table."+name, args...)
}

// Setting is v's entry, its title and change worded in l. A value refused, or the one in effect, reaches no Apply.
func (v Value) Setting(l i18n.Lang) Setting {
	schema := "true or false"
	if v.Enum != nil {
		schema = strings.Join(v.Enum, " or ")
	}
	title := tableText(l, "title_"+strings.NewReplacer(".", "_", "-", "_").Replace(v.Key))
	return Setting{Key: v.Key, Title: title, About: v.About, Value: schema, Get: v.Get,
		Set: func(ctx context.Context, raw json.RawMessage) (*Change, error) {
			var val string
			if v.Enum == nil {
				var b bool
				if err := json.Unmarshal(raw, &b); err != nil {
					return nil, errors.New("value must be true or false")
				}
				val = fmt.Sprint(b)
			} else if err := json.Unmarshal(raw, &val); err != nil || !slices.Contains(v.Enum, val) {
				return nil, fmt.Errorf("value must be %s", schema)
			}
			before, err := v.Get(ctx)
			if err != nil {
				return nil, err
			}
			if before == val {
				return &Change{Summary: tableText(l, "no_change", i18n.Args{"title": title})}, nil
			}
			show := func(s string) string {
				if v.Enum == nil {
					return tableText(l, map[string]string{"true": "on", "false": "off"}[s])
				}
				return s
			}
			return &Change{Summary: tableText(l, "change", i18n.Args{"title": title, "before": show(before), "after": show(val)}),
				Apply: func(ctx context.Context, _ map[string]string) (string, error) {
					if err := v.Put(ctx, val); err != nil {
						return "", err
					}
					return v.Key + " is now " + val + ".", nil
				}}, nil
		}}
}

// strictJSON decodes raw, one JSON value, into v, refusing fields v does not have.
func strictJSON(raw json.RawMessage, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("more than one JSON value")
	}
	return nil
}
