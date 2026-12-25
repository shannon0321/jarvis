// Package pgjson holds the one rule of PostgreSQL's jsonb that Go's encoding/json does not share: a document may not
// contain the NUL character (written \u0000 in JSON text) anywhere, in a string value or in an object key. The
// database refuses such a document with "unsupported Unicode escape sequence" (SQLSTATE 22P05), and the store that
// wrote it loses its whole save. The text \u0000 spelled out as the six characters backslash, u, 0, 0, 0, 0 (JSON
// "\\u0000") is ordinary text and is accepted.
//
// The package depends on the standard library only, so the database layer and the test doubles of every store can use
// the same check.
package pgjson

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// Check reports the first object key or string value of the JSON document raw that holds a NUL character. The check
// decodes the document: it looks at characters, not at the text of escapes.
func Check(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("pgjson: not a JSON document: %w", err)
		}
		if s, ok := tok.(string); ok && strings.ContainsRune(s, 0) {
			return fmt.Errorf("pgjson: a key or string value holds a NUL character (jsonb refuses \\u0000): %s", excerpt(s))
		}
	}
}

// excerpt quotes the start of s, so a message names what was wrong without printing a long document.
func excerpt(s string) string {
	const limit = 60
	if len(s) > limit {
		return fmt.Sprintf("%q...", s[:limit])
	}
	return fmt.Sprintf("%q", s)
}

// nulEscape is the only way JSON text writes a NUL character.
var nulEscape = []byte(`\u0000`)

// Marshal is json.Marshal that also refuses what jsonb would refuse. JSON text writes a NUL only as the escape \u0000,
// so a document without that text holds none and is not decoded again (a settings write stays one pass over the
// document); one that has it is decoded, because the same six characters after an escaped backslash are ordinary text.
func Marshal(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	if !bytes.Contains(raw, nulEscape) {
		return raw, nil
	}
	if err := Check(raw); err != nil {
		return nil, err
	}
	return raw, nil
}
