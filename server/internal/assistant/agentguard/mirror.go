package agentguard

import "github.com/shannon0321/jarvis/server/internal/proto"

// SuppressManagedMirrors removes unmanaged runtime mirror rows whose session ID is already
// claimed as an alias of a managed runtime session in list or in archived records.
// Real external unmanaged sessions (whose ID is claimed by no managed session) stay visible.
func SuppressManagedMirrors(list []proto.Session, archived func(func(proto.Session) bool)) []proto.Session {
	if len(list) == 0 {
		return list
	}
	claimed := map[string]bool{}
	claim := func(s proto.Session, requireManaged bool) {
		if s.SourceKind != proto.SourceRuntime || s.PaneID != "" || s.IsSubagent {
			return
		}
		if requireManaged && !s.StartedByPersona {
			return
		}
		for _, alias := range s.Aliases() {
			if alias != "" && alias != s.SessionID {
				claimed[alias] = true
			}
		}
	}
	for _, s := range list {
		claim(s, true)
	}
	if archived != nil {
		archived(func(s proto.Session) bool {
			claim(s, false)
			return true
		})
	}
	if len(claimed) == 0 {
		return list
	}
	out := make([]proto.Session, 0, len(list))
	for _, s := range list {
		if s.SourceKind == proto.SourceRuntime && s.PaneID == "" && !s.IsSubagent && !s.StartedByPersona && claimed[s.SessionID] {
			continue
		}
		out = append(out, s)
	}
	return out
}
