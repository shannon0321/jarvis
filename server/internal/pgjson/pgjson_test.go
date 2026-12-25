package pgjson

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestOnlyARealNULIsRefused(t *testing.T) {
	t.Parallel()
	nul := "a\x00b"
	refused := map[string]any{
		"a key":             map[string]int{nul: 1},
		"a nested key":      map[string]any{"x": []any{map[string]int{nul: 1}}},
		"a value":           map[string]string{"x": nul},
		"a value in a list": []string{"ok", nul},
		"a struct field":    struct{ S string }{nul},
	}
	for name, v := range refused {
		if _, err := Marshal(v); err == nil || !strings.Contains(err.Error(), "NUL") {
			t.Errorf("%s: err = %v; want a NUL error", name, err)
		}
	}
	if err := Check([]byte(`{"a\u0000b":1}`)); err == nil {
		t.Error("an escaped NUL in a key passed")
	}
	if err := Check([]byte(`["x\u0000"]`)); err == nil {
		t.Error("an escaped NUL in a value passed")
	}
	for name, doc := range map[string]string{
		"the text of an escape in a value": `{"k":"\\u0000"}`,
		"the text of an escape in a key":   `{"\\u0000":1}`,
		"an empty object":                  `{}`,
		"null":                             `null`,
		"other control characters":         `{"k":"\u0001\u001f\n"}`,
	} {
		if err := Check([]byte(doc)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := Marshal(map[string]string{`\u0000`: `\u0000`}); err != nil {
		t.Errorf("the text of an escape was refused: %v", err)
	}
}

// Marshal decodes a document again only when its text holds the NUL escape: a NUL that arrives already written, inside
// a raw message, is still found, and the text of an escape inside one is still accepted.
func TestANULInsideARawMessageIsRefused(t *testing.T) {
	t.Parallel()
	if _, err := Marshal(map[string]json.RawMessage{"k": json.RawMessage(`{"x":"a\u0000b"}`)}); err == nil || !strings.Contains(err.Error(), "NUL") {
		t.Errorf("a NUL inside a raw message: err = %v; want a NUL error", err)
	}
	if _, err := Marshal(map[string]json.RawMessage{"k": json.RawMessage(`{"x":"a\\u0000b"}`)}); err != nil {
		t.Errorf("the text of an escape inside a raw message was refused: %v", err)
	}
	raw, err := Marshal(map[string]string{"k": "plain"})
	if err != nil || string(raw) != `{"k":"plain"}` {
		t.Errorf("a plain document: %s, %v", raw, err)
	}
}
