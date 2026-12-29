package settings

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

type Kind int

const (
	Bool Kind = iota
	Int
	Enum
	Strings
	String
	JSON
)

// How a change to a setting is guarded (describe reports it).
const (
	// RiskNormal applies at once and answers with before → after.
	RiskNormal = "normal"
	// RiskSensitive waits for the owner's decision on a native card.
	RiskSensitive = "sensitive"
	// RiskSelf can stop the main conversation itself: checked live before it is saved, on probation until a main
	// turn succeeds, rolled back to the last known good configuration when that turn fails.
	RiskSelf = "self"
	// RiskSecret takes a secret, which the owner types on a protected card and never in chat.
	RiskSecret = "secret"
)

// Meta is what describe says about a setting beyond its definition, and how a change of it is undone.
type Meta struct {
	Risk      string          // one of the Risk values; empty is RiskNormal
	Applies   string          // when a change takes effect; empty: once saved
	Preflight string          // what is checked before a change is saved
	Schema    json.RawMessage // the value's JSON Schema, when it has one
	// ReceiptValue reads without side effects when an explicit get initializes the setting.
	ReceiptValue func(context.Context) (string, error)
	// Raw reads the value as set takes it back: with it each change answers with a revert_token.
	Raw func(context.Context) (json.RawMessage, error)
}

type Field struct {
	Key, About string
	Kind       Kind
	Min, Max   int
	Enum       []string
	Value      string
	Decode     func(json.RawMessage) (any, error)
	Check      func(context.Context, any) error
	Get        func(context.Context) (any, error)
	Write      func(context.Context, any) error
	Slow       bool
	Meta       Meta
	// Titled localizes the title when the key's owner keeps it in its own catalog; else it is
	// assistant-settings_registry's title_<slug>.
	Titled func(i18n.Lang) string
}

// Described is the field's Meta with its value schema and the raw read every typed field has.
func (f Field) Described() Meta {
	m := f.Meta
	if m.Schema == nil {
		m.Schema = f.jsonSchema()
	}
	if m.Raw == nil && f.Get != nil {
		m.Raw = func(ctx context.Context) (json.RawMessage, error) {
			v, err := f.Get(ctx)
			if err != nil {
				return nil, err
			}
			return json.Marshal(v)
		}
	}
	return m
}

// jsonSchema is the JSON Schema of a typed value (a JSON field brings its own in Meta).
func (f Field) jsonSchema() json.RawMessage {
	var s map[string]any
	switch f.Kind {
	case Bool:
		s = map[string]any{"type": "boolean"}
	case Int:
		s = map[string]any{"type": "integer", "minimum": f.Min, "maximum": f.Max}
	case Enum:
		s = map[string]any{"type": "string", "enum": f.Enum}
	case Strings:
		s = map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
	case String:
		s = map[string]any{"type": "string"}
	default:
		return nil
	}
	raw, _ := json.Marshal(s)
	return raw
}

func Slug(key string) string { return strings.NewReplacer(".", "_", "-", "_").Replace(key) }

func (f Field) Title(l i18n.Lang) string {
	if f.Titled != nil {
		return f.Titled(l)
	}
	return i18n.T(l, "assistant-settings_registry.title_"+Slug(f.Key))
}

func (f Field) Schema() string {
	switch {
	case f.Value != "":
		return f.Value
	case f.Kind == Bool:
		return "true or false"
	case f.Kind == Int:
		return fmt.Sprintf("a whole number from %d to %d", f.Min, f.Max)
	case f.Kind == Enum:
		return strings.Join(f.Enum, " or ")
	case f.Kind == Strings:
		return "the whole list of strings"
	}
	return "a string"
}

// plain is a value as the model reads it.
func plain(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case bool, int:
		return fmt.Sprint(x)
	}
	raw, _ := json.Marshal(v)
	return string(raw)
}

// shown is a value as the approval card says it, in l.
func (f Field) shown(l i18n.Lang, v any) string {
	if b, ok := v.(bool); ok {
		if b {
			return i18n.T(l, "assistant-settings_registry.on")
		}
		return i18n.T(l, "assistant-settings_registry.off")
	}
	return Clipped(l, plain(v))
}

// setField is a registry setting's set: checked before any card, a no-op when the value is the one in effect.
func (f Field) Prepare(ctx context.Context, raw json.RawMessage) (*Change, error) {
	val, err := f.DecodeValue(raw)
	if err != nil {
		return nil, err
	}
	if f.Check != nil {
		if err := f.Check(ctx, val); err != nil {
			return nil, err
		}
	}
	before, err := f.Get(ctx)
	if err != nil {
		return nil, err
	}
	if plain(before) == plain(val) {
		return &Change{Summary: f.Key + " is unchanged"}, nil
	}
	return &Change{
		Card: func(l i18n.Lang) string {
			return i18n.T(l, "assistant-settings_registry.change", i18n.Args{"title": f.Title(l), "before": f.shown(l, before), "after": f.shown(l, val)})
		},
		Apply: func(ctx context.Context) (string, error) {
			if err := f.Write(ctx, val); err != nil {
				return "", err
			}
			return fmt.Sprintf("%s is now %s.", f.Key, textfmt.Clip(textfmt.OneLine(plain(val)), 200)), nil
		},
	}, nil
}

func (f Field) Definition() assistantwire.Setting {
	return assistantwire.Setting{Key: f.Key, Title: f.Title(i18n.Default), Actions: []string{"get", "set"}, About: f.About, Value: f.Schema()}
}

func (f Field) Read(ctx context.Context) (string, error) {
	v, err := f.Get(ctx)
	if err != nil {
		return "", err
	}
	return OrNone(plain(v)), nil
}

func OrNone(s string) string {
	if strings.TrimSpace(s) == "" {
		return "(none)"
	}
	return s
}

func Clipped(l i18n.Lang, s string) string {
	if strings.TrimSpace(s) == "" {
		s = i18n.T(l, "assistant-settings_tool.none")
	}
	return textfmt.Clip(textfmt.OneLine(s), 120)
}
