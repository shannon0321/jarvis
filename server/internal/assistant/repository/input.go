package repository

import (
	"bytes"
	"encoding/json"
)

// DecodeInput reads a task-repository request body into out: at most 256 KiB, one JSON object without nulls at any
// depth, and no field out does not know. Any other body is the problem "limit" or "invalid". It moved here from the
// assistant's todo_repositories.go unchanged.
func DecodeInput(raw []byte, out any) error {
	if len(raw) > 256<<10 {
		return Problem("limit")
	}
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return Problem("invalid")
	}
	var nonnull func(any) bool
	nonnull = func(v any) bool {
		switch v := v.(type) {
		case nil:
			return false
		case map[string]any:
			for _, f := range v {
				if !nonnull(f) {
					return false
				}
			}
		case []any:
			for _, f := range v {
				if !nonnull(f) {
					return false
				}
			}
		}
		return true
	}
	if _, ok := value.(map[string]any); !ok || !nonnull(value) {
		return Problem("invalid")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(out) != nil {
		return Problem("invalid")
	}
	return nil
}
