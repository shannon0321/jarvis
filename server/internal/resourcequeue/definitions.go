package resourcequeue

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// ErrInvalidDefinition is what CheckDefinitions' refusals wrap.
var ErrInvalidDefinition = errors.New("invalid resource definition")

// CheckDefinitions is what the shared resources registry holds every definition to before it is saved (PUT
// /api/v1/resources, persona_settings machines.resources): a unique id that is a plain reference, a capacity of 1 to 64,
// the computer that reaches the runner and an SSH destination SSH would take, a port that is one, and repositories
// with a name and a place each.
func CheckDefinitions(defs []Definition) error {
	seen := map[string]bool{}
	for _, d := range defs {
		var why string
		switch m := d.Mirror; {
		case !ValidRef(d.ID):
			why = fmt.Sprintf("id %q: letters, digits and . _ / - only, starting with a letter or digit, without \"..\"", d.ID)
		case seen[d.ID]:
			why = fmt.Sprintf("id %q is used twice", d.ID)
		case d.Capacity < 1 || d.Capacity > 64:
			why = fmt.Sprintf("%s: capacity %d is not 1 to 64", d.ID, d.Capacity)
		case m.Machine == "" || strings.ContainsFunc(m.Machine, unicode.IsControl):
			why = d.ID + ": mirror.machine names the computer that reaches the runner"
		case m.Target == "" || strings.HasPrefix(m.Target, "-") || strings.ContainsFunc(m.Target, unicode.IsSpace):
			why = d.ID + ": mirror.target is an SSH destination, without spaces and not starting with -"
		case m.Port < 0 || m.Port > 65535:
			why = fmt.Sprintf("%s: mirror.port %d is not a port", d.ID, m.Port)
		case strings.ContainsFunc(m.Identity, unicode.IsControl):
			why = d.ID + ": mirror.identity is a file path"
		}
		for name, repo := range d.Repositories {
			if why == "" && (strings.TrimSpace(name) == "" || strings.TrimSpace(repo) == "" ||
				strings.ContainsFunc(name+repo, unicode.IsControl)) {
				why = fmt.Sprintf("%s: repositories need a name and a place each (%q)", d.ID, name)
			}
		}
		if why != "" {
			return fmt.Errorf("%w: %s", ErrInvalidDefinition, why)
		}
		seen[d.ID] = true
	}
	return nil
}
