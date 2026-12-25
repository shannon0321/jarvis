package sessions

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Session rows carry the model a transcript reports, including any upstream gateway routing prefix ("route-a/model-x",
// "passthrough/vendor/model"), so clients show which channel actually served the turn while RequestedModel keeps the
// launcher's requested id for carry-over (#10125). NormalizeRowModel trims white
// space and clears stand-in placeholders such as "<synthetic>".
func NormalizeRowModel(s *proto.Session) {
	if s == nil {
		return
	}
	s.Model = strings.TrimSpace(s.Model)
	if IsBracketedModel(s.Model) {
		s.Model = ""
	}
}

// IsBracketedModel: a stand-in marker such as "<synthetic>", not a model id.
func IsBracketedModel(id string) bool {
	return strings.HasPrefix(id, "<") && strings.HasSuffix(id, ">")
}
