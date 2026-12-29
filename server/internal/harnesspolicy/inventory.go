package harnesspolicy

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// OnDemand identifies rows fetched by request on the sessions_delta channel.
// A retained list can predate the declaration.
func OnDemand(s *proto.Session) bool {
	if h := s.Hierarchy; h != nil && h.OnDemand != nil {
		return *h.OnDemand
	}
	return LegacyOnDemand(s)
}

// LegacyOnDemand identifies inventory a delta reader can fetch without sessions_on_demand_v1.
func LegacyOnDemand(s *proto.Session) bool {
	return s.SourceKind == "codex_history"
}

// ProjectHistory preserves the source declaration across manager projections.
func ProjectHistory(s *proto.Session) {
	if OnDemand(s) {
		s.SetOnDemand(true)
	}
}

func coordinatorRuntime(s *proto.Session) bool {
	return s.SourceKind == proto.SourceRuntime && s.SourceInstanceID == "agy"
}

// ChildOnly reports whether the coordinator owns this worker's interactions.
// The reserved title is evidence only on legacy companion rows without a user title or a direct question.
func ChildOnly(s *proto.Session) bool {
	if h := s.Hierarchy; h != nil && h.ChildOnly != nil {
		return *h.ChildOnly
	}
	if !coordinatorRuntime(s) || s.AskingParentSessionID() != "" {
		return false
	}
	if s.IsSubagent || (s.ParentSessionID != "" && s.ParentSessionID != s.SessionID) ||
		(s.RootSessionID != "" && s.RootSessionID != s.SessionID) {
		return true
	}
	role, named := strings.CutPrefix(strings.TrimSpace(s.Title), "Swarm Worker (")
	role, closed := strings.CutSuffix(role, ")")
	return !s.TitleManual && s.TitleSource != proto.TitleSourceManual && named && closed && strings.TrimSpace(role) != ""
}

// ProjectChild pins the interaction owner before a display title can replace
// the source title. Explicit false keeps a renamed coordinator independent.
func ProjectChild(s *proto.Session) bool {
	child := ChildOnly(s)
	if coordinatorRuntime(s) {
		s.SetChildOnly(child)
	}
	if child {
		s.IsSubagent = true
	}
	return child
}
