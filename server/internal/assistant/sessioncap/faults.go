package sessioncap

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/pasteparse"
)

// A refused policy document names every fault at once, each by its path, never quoting what the document carries.

type refusedDocument struct {
	first  error
	issues []assistantwire.ValidationIssue
}

func (e refusedDocument) Error() string { return e.first.Error() }
func (e refusedDocument) Unwrap() error { return e.first }

// ValidationIssues are the document's faults (assistantwire.InvalidDocument).
func (e refusedDocument) ValidationIssues() []assistantwire.ValidationIssue { return e.issues }

// faults collects the faults of one document.
type faults struct{ refusedDocument }

func (f *faults) add(err error, path, issue, expected, example string) {
	if f.first == nil {
		f.first = err
	}
	if len(f.issues) < assistantwire.MaxValidationIssues {
		f.issues = append(f.issues, assistantwire.ValidationIssue{Path: path, Issue: issue, Expected: expected, Example: example})
	}
}

func (f *faults) err() error {
	if f.first == nil {
		return nil
	}
	return f.refusedDocument
}

var pathName = lazyre.New(`^[A-Za-z0-9_.-]{1,40}$`)

// shown is a value of the document as an error quotes it: "?" for one that could be a secret.
func shown(value string) string {
	if pasteparse.SecretValue(value) {
		return "?"
	}
	return value
}

// safeName is a key of the document as a path shows it: "?" for one that could be a secret pasted as a key.
func safeName(name string) string {
	if !pathName.MatchString(name) || pasteparse.SecretValue(name) {
		return "?"
	}
	return name
}

var policyFields = []string{"extends", "meta", "allow", "deny", "eager", "lazy", "ask", "allow_exec"}

// decodeIssues reads a document encoding/json refused: every key it does not have, else what the decoder said.
func decodeIssues(raw []byte, err error) []assistantwire.ValidationIssue {
	var f faults
	const shape = `{"version":1,"roles":{"worker":{"deny":["a2a_create"]}}}`
	var top map[string]json.RawMessage
	if json.Unmarshal(raw, &top) != nil {
		f.add(err, "$", "not one JSON object", "a policy document", shape)
		return f.issues
	}
	unknown := func(at, key string, known []string) bool {
		if slices.ContainsFunc(known, func(k string) bool { return strings.EqualFold(k, key) }) {
			return false
		}
		f.add(err, at+"."+safeName(key), "not a field of a policy document", strings.Join(known, ", "), shape)
		return true
	}
	for _, key := range slices.Sorted(maps.Keys(top)) {
		unknown("$", key, []string{"version", "roles"})
	}
	var roles map[string]map[string]json.RawMessage
	if json.Unmarshal(top["roles"], &roles) == nil {
		for _, role := range slices.Sorted(maps.Keys(roles)) {
			for _, key := range slices.Sorted(maps.Keys(roles[role])) {
				unknown("$.roles."+safeName(role), key, policyFields)
			}
		}
	}
	if len(f.issues) > 0 {
		return f.issues
	}
	var mismatch *json.UnmarshalTypeError
	var syntax *json.SyntaxError
	switch {
	case errors.As(err, &mismatch):
		f.add(err, "$."+mismatch.Field, "wrong JSON type", mismatch.Type.String(), shape)
	case errors.As(err, &syntax):
		f.add(err, "$", fmt.Sprintf("not valid JSON at byte %d", syntax.Offset), "a policy document", shape)
	default:
		f.add(err, "$", "cannot be read as a policy document", "a policy document", shape)
	}
	return f.issues
}
