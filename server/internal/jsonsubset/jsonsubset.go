// Package jsonsubset checks JSON values against a subset of JSON Schema: model.complete's json_schema (#6102, the
// assistant's model_rpc.go) and a subscription's tool arguments against the tool's input_schema
// (internal/subscriptions) use the same rules.
package jsonsubset

import (
	"bytes"
	"encoding/json"
	"fmt"
	"iter"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// The common keywords of structured output are checked: type, enum, const, properties, required,
// additionalProperties, dependentSchemas, items, prefixItems, min/maxItems, min/maxLength, minimum/maximum (and the exclusive ones),
// anyOf / oneOf / allOf, and local $ref (#/$defs/…, #/definitions/…). Others (format, pattern…) are left to the
// model and the caller. The schema itself is never rewritten.

// Compile reads a schema: a JSON object, whose local $refs resolve.
func Compile(raw json.RawMessage) (map[string]any, error) {
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("json_schema is not JSON: %w", err)
	}
	root, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("json_schema must be an object")
	}
	if err := checkRefs(root, root, 0); err != nil {
		return nil, err
	}
	return root, nil
}

func checkRefs(root map[string]any, node any, depth int) error {
	if depth > 64 {
		return fmt.Errorf("json_schema is nested too deep")
	}
	switch n := node.(type) {
	case map[string]any:
		if ref, ok := n["$ref"].(string); ok {
			if _, err := resolveRef(root, ref); err != nil {
				return err
			}
		}
		for _, v := range n {
			if err := checkRefs(root, v, depth+1); err != nil {
				return err
			}
		}
	case []any:
		for _, v := range n {
			if err := checkRefs(root, v, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

func resolveRef(root map[string]any, ref string) (map[string]any, error) {
	if ref == "#" {
		return root, nil
	}
	path, ok := strings.CutPrefix(ref, "#/")
	if !ok {
		return nil, fmt.Errorf("json_schema: only local $ref is supported, not %q", ref)
	}
	var cur any = root
	for _, part := range strings.Split(path, "/") {
		part = strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("json_schema: $ref %q does not resolve", ref)
		}
		if cur, ok = m[part]; !ok {
			return nil, fmt.Errorf("json_schema: $ref %q does not resolve", ref)
		}
	}
	m, ok := cur.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("json_schema: $ref %q is not a schema", ref)
	}
	return m, nil
}

// Decode reads one JSON value with its numbers as json.Number, as Validate expects them.
func Decode(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, fmt.Errorf("more than one JSON value")
	}
	return v, nil
}

// Validate says what in v does not match the compiled schema root, "" when it does. v holds numbers as json.Number
// (Decode).
func Validate(root map[string]any, v any) string { return ValidateAt(root, root, v, "$", 0) }

// ValidateAt says what in v, found at at, does not match schema, a part of root; "" when it does.
func ValidateAt(root, schema map[string]any, v any, at string, depth int) string {
	for problem := range validateAt(root, schema, v, at, depth, false) {
		return problem.Text
	}
	return ""
}

// Violation is one violation Problems reports, with the schema keyword it breaks ("$ref" for a schema that does not
// resolve, "depth" for a value nested too deep).
type Violation struct {
	Keyword string
	Text    string
}

// Violations is Problems with the keyword each violation breaks.
func Violations(root map[string]any, v any, at string) iter.Seq[Violation] {
	return validateAt(root, root, v, at, 0, true)
}

func validateAt(root, schema map[string]any, v any, at string, depth int, patterns bool) iter.Seq[Violation] {
	return func(yield0 func(Violation) bool) {
		yield := func(keyword, text string) bool { return yield0(Violation{keyword, text}) }
		if depth > 64 {
			yield("depth", at+": nested too deep")
			return
		}
		if ref, ok := schema["$ref"].(string); ok {
			target, err := resolveRef(root, ref)
			if err != nil {
				yield("$ref", err.Error())
				return
			}
			for problem := range validateAt(root, target, v, at, depth+1, patterns) {
				if !yield0(problem) {
					return
				}
			}
		}
		if t, ok := schema["type"]; ok {
			var types []string
			switch t := t.(type) {
			case string:
				types = []string{t}
			case []any:
				for _, x := range t {
					if s, ok := x.(string); ok {
						types = append(types, s)
					}
				}
			}
			if len(types) > 0 && !anyType(v, types) {
				yield("type", fmt.Sprintf("%s: should be %s, is %s", at, strings.Join(types, " or "), jsonType(v)))
				return
			}
		}
		if e, ok := schema["enum"].([]any); ok && !slices.ContainsFunc(e, func(x any) bool { return schemaEqual(x, v) }) {
			if !yield("enum", fmt.Sprintf("%s: should be one of %s", at, compact(e))) {
				return
			}
		}
		if c, ok := schema["const"]; ok && !schemaEqual(c, v) && !yield("const", fmt.Sprintf("%s: should be %s", at, compact(c))) {
			return
		}
		for _, key := range []string{"allOf", "anyOf", "oneOf"} {
			list, _ := schema[key].([]any)
			var failed int
			var first string
			for _, sub := range list {
				m, _ := sub.(map[string]any)
				if m == nil {
					continue
				}
				for problem := range validateAt(root, m, v, at, depth+1, patterns) {
					if key == "allOf" {
						if !yield0(problem) {
							return
						}
						continue
					}
					failed++
					if first == "" {
						first = problem.Text
					}
					break
				}
			}
			// As in Validate, oneOf is taken as anyOf.
			if len(list) > 0 && failed == len(list) && !yield(key, fmt.Sprintf("%s: matches none of %s (%s)", at, key, first)) {
				return
			}
		}
		switch x := v.(type) {
		case map[string]any:
			props, _ := schema["properties"].(map[string]any)
			if req, ok := schema["required"].([]any); ok {
				for _, r := range req {
					if name, ok := r.(string); ok {
						if _, has := x[name]; !has && !yield("required", fmt.Sprintf("%s: missing required %q", at, name)) {
							return
						}
					}
				}
			}
			deps, _ := schema["dependentSchemas"].(map[string]any)
			for _, name := range slices.Sorted(maps.Keys(x)) {
				// A property can constrain the whole object, including its siblings.
				if dep, ok := deps[name].(map[string]any); ok {
					for problem := range validateAt(root, dep, x, at, depth+1, patterns) {
						if !yield0(problem) {
							return
						}
					}
				}
				sub, ok := props[name].(map[string]any)
				if !ok {
					switch extra := schema["additionalProperties"].(type) {
					case bool:
						if !extra && !yield("additionalProperties", fmt.Sprintf("%s: unexpected property %q", at, name)) {
							return
						}
					case map[string]any:
						sub = extra
					}
				}
				if sub != nil {
					for problem := range validateAt(root, sub, x[name], at+"."+name, depth+1, patterns) {
						if !yield0(problem) {
							return
						}
					}
				}
			}
		case []any:
			if n, ok := number(schema["minItems"]); ok && float64(len(x)) < n && !yield("minItems", fmt.Sprintf("%s: should have at least %v items, has %d", at, n, len(x))) {
				return
			}
			if n, ok := number(schema["maxItems"]); ok && float64(len(x)) > n && !yield("maxItems", fmt.Sprintf("%s: should have at most %v items, has %d (actual=%d limit=%v unit=items)", at, n, len(x), len(x), n)) {
				return
			}
			prefix, _ := schema["prefixItems"].([]any)
			for i, item := range x {
				index := i
				if patterns {
					index++
				}
				sub, _ := schema["items"].(map[string]any)
				if i < len(prefix) {
					sub, _ = prefix[i].(map[string]any)
				}
				if sub != nil {
					for problem := range validateAt(root, sub, item, fmt.Sprintf("%s[%d]", at, index), depth+1, patterns) {
						if !yield0(problem) {
							return
						}
					}
				}
			}
		case string:
			n := float64(utf8.RuneCountInString(x))
			if m, ok := number(schema["minLength"]); ok && n < m && !yield("minLength", fmt.Sprintf("%s: should be at least %v characters", at, m)) {
				return
			}
			if m, ok := number(schema["maxLength"]); ok && n > m && !yield("maxLength", fmt.Sprintf("%s: should be at most %v characters (actual=%v limit=%v unit=runes)", at, m, n, m)) {
				return
			}
			if p, ok := schema["pattern"].(string); ok && patterns {
				if p == `\S` {
					if strings.TrimSpace(x) == "" {
						yield("pattern", at+": should not be blank")
					}
				} else if matched, _ := regexp.MatchString(p, x); !matched {
					yield("pattern", fmt.Sprintf("%s: should match %s", at, p))
				}
			}
		case json.Number:
			f, _ := x.Float64()
			if m, ok := number(schema["minimum"]); ok && f < m && !yield("minimum", fmt.Sprintf("%s: should be at least %v", at, m)) {
				return
			}
			if m, ok := number(schema["maximum"]); ok && f > m && !yield("maximum", fmt.Sprintf("%s: should be at most %v", at, m)) {
				return
			}
			if m, ok := number(schema["exclusiveMinimum"]); ok && f <= m && !yield("exclusiveMinimum", fmt.Sprintf("%s: should be more than %v", at, m)) {
				return
			}
			if m, ok := number(schema["exclusiveMaximum"]); ok && f >= m {
				yield("exclusiveMaximum", fmt.Sprintf("%s: should be less than %v", at, m))
			}
		}
	}
}

func anyType(v any, types []string) bool {
	for _, t := range types {
		switch t {
		case "object":
			if _, ok := v.(map[string]any); ok {
				return true
			}
		case "array":
			if _, ok := v.([]any); ok {
				return true
			}
		case "string":
			if _, ok := v.(string); ok {
				return true
			}
		case "boolean":
			if _, ok := v.(bool); ok {
				return true
			}
		case "null":
			if v == nil {
				return true
			}
		case "number":
			if _, ok := v.(json.Number); ok {
				return true
			}
		case "integer":
			if n, ok := v.(json.Number); ok {
				if f, err := n.Float64(); err == nil && f == math.Trunc(f) {
					return true
				}
			}
		}
	}
	return false
}

func jsonType(v any) string {
	switch v.(type) {
	case map[string]any:
		return "an object"
	case []any:
		return "an array"
	case string:
		return "a string"
	case bool:
		return "a boolean"
	case json.Number:
		return "a number"
	case nil:
		return "null"
	}
	return "unknown"
}

func number(v any) (float64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	f, err := n.Float64()
	return f, err == nil
}

func schemaEqual(a, b any) bool {
	if x, ok := a.(json.Number); ok {
		if y, ok := b.(json.Number); ok {
			fx, e1 := x.Float64()
			fy, e2 := y.Float64()
			return e1 == nil && e2 == nil && fx == fy
		}
		return false
	}
	return compact(a) == compact(b)
}

func compact(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
