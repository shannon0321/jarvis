package settings

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
)

// DecodeValue reads a value of the field's kind, refusing null and anything of another kind. A JSON field's Decode
// says itself what it takes, null included (a field that can be unset).
func (f Field) DecodeValue(raw json.RawMessage) (any, error) {
	bad := fmt.Errorf("value must be %s", f.Schema())
	if f.Kind == JSON && len(raw) > 0 {
		return f.Decode(raw)
	}
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, bad
	}
	switch f.Kind {
	case Bool:
		var v bool
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, bad
		}
		return v, nil
	case Int:
		var v int
		if err := json.Unmarshal(raw, &v); err != nil || v < f.Min || v > f.Max {
			return nil, bad
		}
		return v, nil
	case Enum:
		var v string
		if err := json.Unmarshal(raw, &v); err != nil || !slices.Contains(f.Enum, v) {
			return nil, bad
		}
		return v, nil
	case Strings:
		var v []string
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, bad
		}
		if v == nil {
			v = []string{}
		}
		return v, nil
	}
	var v string
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, bad
	}
	return v, nil
}
