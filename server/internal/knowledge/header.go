package knowledge

import (
	"bytes"
	"errors"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// updateHeader writes meta into a page's header. Only the lines of a field that changed are
// written: every other field keeps its form, its comments and what a reader takes it for, such as
// a version of 1.10 or a bare date.
func updateHeader(header string, meta map[string]any) (string, error) {
	before, err := pageMetadata(header)
	if err != nil {
		return "", err
	}
	var doc yaml.Node
	if yaml.Unmarshal([]byte(header), &doc) != nil {
		return "", errors.New("invalid knowledge frontmatter")
	}
	encode := func(value any) []byte {
		data, encodeErr := yaml.Marshal(value)
		err = errors.Join(err, encodeErr)
		return bytes.TrimSuffix(data, []byte("\n"))
	}
	field := func(key string, value any) []string {
		return strings.Split(string(encode(map[string]any{key: value})), "\n")
	}
	var lines []string
	if header != "" {
		lines = strings.Split(header, "\n")
	}
	var fields []*yaml.Node // a key, then its value
	if len(doc.Content) > 0 {
		fields = doc.Content[0].Content
	}
	// From the last field up, so that the lines of the ones above stay where they are.
	next := len(lines)
	for i := len(fields) - 2; i >= 0; i -= 2 {
		key, start, end := fields[i].Value, fields[i].Line-1, next
		for next = start; end > start+1 && (strings.TrimSpace(lines[end-1]) == "" || lines[end-1][0] == '#'); {
			end-- // what stands above the next field belongs to that
		}
		value, kept := meta[key]
		switch {
		case !kept:
			lines = slices.Delete(lines, start, end)
		case !slices.Equal(field(key, value), field(key, before[key])):
			lines = slices.Replace(lines, start, end, field(key, value)...)
		}
	}
	for _, key := range sortedKeys(meta) {
		if _, present := before[key]; !present {
			lines = append(lines, field(key, meta[key])...)
		}
	}
	updated := strings.Join(lines, "\n")
	// A header that is not one field below the other, such as {a: 1}, has no lines of its own to a field.
	if after, parseErr := pageMetadata(updated); parseErr != nil || !bytes.Equal(encode(after), encode(meta)) {
		updated = string(encode(meta))
	}
	if err != nil {
		return "", errors.New("could not encode the knowledge frontmatter")
	}
	return updated, nil
}
