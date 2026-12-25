package harness

import (
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// DeduplicateRuntimeMirrors ensures managed runtime sessions carry their canonical
// "<agent>-<conversation>" alias and drops unmanaged mirror rows whose underlying
// native conversation is already claimed by a managed session (including archived
// managed sessions or sessions on another active runner generation).
// External sessions whose conversation is not claimed by any managed row remain intact.
func DeduplicateRuntimeMirrors(rows []proto.Session, convOf func(string) string) []proto.Session {
	if len(rows) == 0 || convOf == nil {
		return rows
	}
	claimed := map[string]bool{}
	for i := range rows {
		s := &rows[i]
		if s.IsSubagent || s.PaneID != "" || s.Agent == "" {
			continue
		}
		conv := convOf(s.SessionID)
		if conv == "" {
			continue
		}
		canonical := s.Agent + "-" + conv
		if s.StartedByPersona || s.SessionID != canonical {
			claimed[canonical] = true
			if s.SessionID != canonical && !slices.Contains(s.Aliases(), canonical) {
				s.SetAliases(append([]string{canonical}, s.Aliases()...))
			}
		}
	}
	if len(claimed) == 0 {
		return rows
	}
	out := rows[:0]
	for _, s := range rows {
		if !s.IsSubagent && s.PaneID == "" && !s.StartedByPersona && s.Agent != "" {
			canonical := s.SessionID
			if conv := convOf(s.SessionID); conv != "" {
				canonical = s.Agent + "-" + conv
			} else if !strings.HasPrefix(s.SessionID, s.Agent+"-") {
				canonical = ""
			}
			if canonical != "" && s.SessionID == canonical && claimed[canonical] {
				continue
			}
		}
		out = append(out, s)
	}
	return out
}
