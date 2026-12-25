package main

import (
	"encoding/json"
	"encoding/json/jsontext"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type wireShape struct {
	Ref                  string               `json:"$ref"`
	Type                 string               `json:"type"`
	Properties           map[string]wireShape `json:"properties"`
	Required             []string             `json:"required"`
	Items                *wireShape           `json:"items"`
	AdditionalProperties *wireShape           `json:"additionalProperties"`
	OneOf                []wireShape          `json:"oneOf"`
}

type wireDefinitions map[string]wireShape
type wireCoverage map[string]map[string]bool
type wireObject map[string]jsontext.Value

func readCoreContract(t *testing.T) wireDefinitions {
	t.Helper()
	type document struct {
		Definitions wireDefinitions `json:"$defs"`
	}
	return readWireFile[document](t, "../../../../schema/wire/core.schema.json").Definitions
}

func readWireFile[T any](t *testing.T, path string) T {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return decodeWire[T](t, data)
}

func decodeWire[T any](t *testing.T, data []byte) T {
	t.Helper()
	var decoded T
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

func (defs wireDefinitions) observe(t *testing.T, shape wireShape, value jsontext.Value, at string, seen wireCoverage) {
	t.Helper()
	var fields map[string]bool
	if shape.Ref != "" {
		name := strings.TrimPrefix(shape.Ref, "#/$defs/")
		definition, ok := defs[name]
		if !ok {
			t.Fatalf("%s: missing schema reference %q", at, shape.Ref)
		}
		shape = definition
		if seen != nil {
			if seen[name] == nil {
				seen[name] = map[string]bool{}
			}
			fields = seen[name]
		}
	}
	if len(shape.OneOf) > 0 {
		matches := 0
		for _, branch := range shape.OneOf {
			if branch.acceptsKind(value.Kind()) {
				matches++
				defs.observe(t, branch, value, at, seen)
			}
		}
		if matches != 1 {
			t.Errorf("%s: JSON kind %q matches %d union branches", at, value.Kind(), matches)
		}
	}
	if !shape.acceptsKind(value.Kind()) {
		t.Errorf("%s: JSON kind %q violates schema type %q", at, value.Kind(), shape.Type)
		return
	}
	if shape.Items != nil {
		for _, element := range decodeWire[[]jsontext.Value](t, value) {
			defs.observe(t, *shape.Items, element, at+"[]", seen)
		}
	}
	if shape.Properties == nil && shape.AdditionalProperties == nil {
		return
	}
	object := decodeWire[wireObject](t, value)
	for _, key := range shape.Required {
		if _, ok := object[key]; !ok {
			t.Errorf("%s.%s: required field was omitted", at, key)
		}
	}
	for key, member := range object {
		if property, ok := shape.Properties[key]; ok {
			if fields != nil {
				fields[key] = true
			}
			defs.observe(t, property, member, at+"."+key, seen)
		} else if shape.AdditionalProperties != nil {
			defs.observe(t, *shape.AdditionalProperties, member, at+"."+key, seen)
		} else {
			t.Errorf("%s.%s: emitted field is absent from the schema", at, key)
		}
	}
}

func (shape wireShape) acceptsKind(kind jsontext.Kind) bool {
	switch shape.Type {
	case "":
		return true
	case "boolean":
		return kind == 't' || kind == 'f'
	case "integer", "number":
		return kind == '0'
	case "object":
		return kind == '{'
	case "array":
		return kind == '['
	case "string":
		return kind == '"'
	case "null":
		return kind == 'n'
	default:
		return false
	}
}

func (defs wireDefinitions) observeRoot(t *testing.T, name string, data []byte, seen wireCoverage) {
	t.Helper()
	defs.observe(t, wireShape{Ref: "#/$defs/" + name}, data, name, seen)
}

func encodeWire(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestCoreSamplesExerciseEveryDeclaredProperty(t *testing.T) {
	t.Parallel()
	defs := readCoreContract(t)
	seen := wireCoverage{}
	for _, zero := range []any{proto.Item{}, proto.Session{}, proto.Interaction{}, proto.SessionLive{}} {
		goType := reflect.TypeOf(zero)
		name := goType.Name() + "Wire"
		defs.observeRoot(t, name, encodeWire(t, zero), seen)
		populated := sample(goType, map[reflect.Type]bool{}).Interface()
		defs.observeRoot(t, name, encodeWire(t, populated), seen)
	}
	properties := 0
	for name, definition := range defs {
		fields, ok := seen[name]
		if !ok {
			t.Errorf("%s: no serialized sample reaches this definition", name)
			continue
		}
		properties += len(fields)
		for key := range definition.Properties {
			if !fields[key] {
				t.Errorf("%s.%s: no serialized sample emits this field", name, key)
			}
		}
	}
	t.Logf("serialized samples reached %d definitions and %d properties", len(seen), properties)
}
