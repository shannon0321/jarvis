// Command wireschema derives the public JSON contract from the Go wire structs.
// Its output feeds the existing schema/wire generator and fixture validator.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type schema map[string]any
type definitions map[string]schema

// wireType follows encoding/json including the custom scalar encoders in proto.
func (defs definitions) wireType(t reflect.Type) schema {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t {
	case reflect.TypeFor[json.RawMessage]():
		return schema{}
	case reflect.TypeFor[time.Time](), reflect.TypeFor[proto.TitleSource]():
		return schema{"type": "string"}
	case reflect.TypeFor[proto.PermissionModeSet](), reflect.TypeFor[proto.Actors]():
		return schema{"type": "array", "items": schema{"type": "string"}}
	}
	switch t.Kind() {
	case reflect.String:
		return schema{"type": "string"}
	case reflect.Bool:
		return schema{"type": "boolean"}
	case reflect.Float32, reflect.Float64:
		return schema{"type": "number"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return schema{"type": "integer"}
	case reflect.Array, reflect.Slice:
		if t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8 {
			return schema{"type": "string"}
		}
		return schema{"type": "array", "items": defs.wireType(t.Elem())}
	case reflect.Map:
		return schema{"type": "object", "additionalProperties": defs.wireType(t.Elem())}
	case reflect.Interface:
		return schema{}
	case reflect.Struct:
		name := t.Name() + "Wire"
		if t.Name() == "" {
			panic(fmt.Sprintf("unnamed struct %v", t))
		}
		if _, ok := defs[name]; !ok {
			props := schema{}
			obj := schema{"type": "object", "properties": props}
			defs[name] = obj
			req := defs.fields(t, props)
			if t == reflect.TypeFor[proto.Session]() {
				// Session.MarshalJSON flattens its optional hierarchy and emits the v1 spelling.
				defs.fields(reflect.TypeFor[proto.SessionHierarchy](), props)
				props["started_by_jarvis"] = schema{"type": "boolean"}
				req = append(req, "started_by_jarvis")
			}
			if len(req) > 0 {
				obj["required"] = req
			}
		}
		return schema{"$ref": "#/$defs/" + name}
	default:
		panic(fmt.Sprintf("no wire format for %v", t))
	}
}

func (defs definitions) fields(t reflect.Type, props schema) []string {
	var required []string
	for f := range t.Fields() {
		if !f.IsExported() {
			continue
		}
		tag := strings.Split(f.Tag.Get("json"), ",")
		key := tag[0]
		if key == "-" {
			continue
		}
		if key == "" && f.Anonymous {
			child := f.Type
			if child.Kind() == reflect.Pointer {
				defs.fields(child.Elem(), props)
			} else {
				required = append(required, defs.fields(child, props)...)
			}
			continue
		}
		if key == "" {
			key = f.Name
		}
		if _, exists := props[key]; exists {
			panic("ambiguous field " + key + " on " + t.String())
		}
		// encoding/json v1 keeps zero structs (including time.Time) under omitempty.
		omit := slices.Contains(tag, "omitzero") || slices.Contains(tag, "omitempty") && f.Type.Kind() != reflect.Struct
		if !omit {
			required = append(required, key)
		}
		value := defs.wireType(f.Type)
		// A non-nil pointer to a nil collection writes null even when a nil pointer is omitted.
		typ := f.Type
		if typ.Kind() == reflect.Pointer {
			typ = typ.Elem()
		}
		collection := typ.Kind() == reflect.Map || typ.Kind() == reflect.Slice
		if len(value) > 0 && (collection && (!omit || typ != f.Type) || !omit && f.Type.Kind() == reflect.Pointer) {
			value = schema{"oneOf": []any{value, schema{"type": "null"}}}
		}
		props[key] = value
	}
	return required
}

func main() {
	defs := definitions{}
	samples := map[string][]any{}
	for _, t := range []reflect.Type{reflect.TypeFor[proto.Item](), reflect.TypeFor[proto.Session](), reflect.TypeFor[proto.Interaction](), reflect.TypeFor[proto.SessionLive]()} {
		defs.wireType(t)
		if len(os.Args) == 2 && os.Args[1] == "-samples" {
			samples[t.Name()+"Wire"] = []any{reflect.Zero(t).Interface(), sample(t, map[reflect.Type]bool{}).Interface()}
		}
	}
	if len(samples) > 0 {
		if err := json.NewEncoder(os.Stdout).Encode(samples); err != nil {
			panic(err)
		}
		return
	}
	doc := schema{
		"$schema":     "https://json-schema.org/draft/2020-12/schema",
		"$id":         "core.schema.json",
		"title":       "Core messages",
		"description": "Generated from internal/proto by wireschema. Edit the Go wire declarations.",
		"x-out":       schema{"ts": "web/src/lib/core-wire.ts"},
		"$defs":       defs,
	}
	if err := json.NewEncoder(os.Stdout).Encode(doc); err != nil {
		panic(err)
	}
}
