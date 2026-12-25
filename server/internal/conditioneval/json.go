package conditioneval

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
)

// JSON selects a value with a JSON Pointer and returns its canonical representation.
func JSON(body []byte, pointer string, expected json.RawMessage) (string, bool) {
	decode := func(data []byte) (any, bool) {
		if !json.Valid(data) {
			return nil, false
		}
		d := json.NewDecoder(bytes.NewReader(data))
		d.UseNumber()
		var v any
		err := d.Decode(&v)
		return v, err == nil
	}
	selected, ok := decode(body)
	if !ok {
		return "", false
	}
	if pointer != "" {
		for _, part := range strings.Split(strings.TrimPrefix(pointer, "/"), "/") {
			part = strings.NewReplacer("~1", "/", "~0", "~").Replace(part)
			switch v := selected.(type) {
			case map[string]any:
				selected, ok = v[part]
				if !ok {
					return "", false
				}
			case []any:
				i, err := strconv.Atoi(part)
				if err != nil || i < 0 || i >= len(v) || strconv.Itoa(i) != part {
					return "", false
				}
				selected = v[i]
			default:
				return "", false
			}
		}
	}
	canonical, _ := json.Marshal(selected)
	if len(expected) == 0 {
		return string(canonical), true
	}
	want, ok := decode(expected)
	return string(canonical), ok && reflect.DeepEqual(selected, want)
}
