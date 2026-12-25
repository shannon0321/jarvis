package toolreg

import (
	"encoding/json"
	"fmt"
)

// Fields preserves argument presence for tools that select among several operations.
func Fields(name string, args json.RawMessage) (map[string]json.RawMessage, error) {
	fields := map[string]json.RawMessage{}
	if len(args) > 0 {
		if err := json.Unmarshal(args, &fields); err != nil {
			return nil, fmt.Errorf("%s: invalid arguments: %w", name, err)
		}
	}
	return fields, nil
}

// FieldString is a string field, "" when it is absent or not a string.
func FieldString(fields map[string]json.RawMessage, key string) string {
	var v string
	_ = json.Unmarshal(fields[key], &v)
	return v
}
